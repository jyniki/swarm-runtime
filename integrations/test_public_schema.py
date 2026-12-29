"""Check the published Draft 2020-12 envelope against a disposable Runtime."""
import http.client
import json
from pathlib import Path
import sys

from jsonschema import Draft202012Validator

from fixture import binary
from quickstart import request
from studio_demo import demo
from test_contract import check_diagnostics


def check(exe):
    schema = json.loads((Path(__file__).resolve().parents[1] / 'docs/swarm-6-schema.json').read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    invalid = []

    def reject(name, value):
        if validator.is_valid(value):
            invalid.append(name)

    with demo(exe) as (state, _, run):
        def cli(*args):
            return json.loads(run(exe, *args).stdout)

        settings = json.loads((state / 'studio.json').read_text())
        headers = {'Authorization': 'Bearer ' + settings['token'], 'X-Swarm-Protocol': 'swarm/6',
                   'X-Swarm-Instance': settings['instance']}

        def health(protocol, status):
            conn = http.client.HTTPConnection(settings['address'], timeout=10)
            try:
                conn.request('GET', '/v1/health', headers={**headers, 'X-Swarm-Protocol': protocol})
                response = conn.getresponse()
                assert response.status == status
                return json.loads(response.read())
            finally:
                conn.close()

        admin = cli('health')
        client = health('swarm/6', 200)
        error = health('swarm/5', 409)
        payload = state / 'request.json'
        payload.write_text(json.dumps(request('L3')))
        rid = cli('submit', payload, '--key', 'schema-demo')['id']
        assert cli('wait', rid, '20')['state'] == 'ready'
        receipt = cli('receipt', 'schema-demo')
        page = cli('turns', rid)
        evidence = cli('evidence', rid)
        assert receipt['turn_id'] == page['items'][0]['id']
        assert evidence['configured_checks_passed'] and not evidence['calls']
        for value in (admin, client, error, receipt, page, evidence):
            validator.validate(value)
        for record in (admin, client):
            for other in ('4.0.0-alpha.6', '4.0.0-alpha.8'):
                reject('wrong runtime version', dict(record, version=other))
            for fields in [dict(owner='a/b'), dict(owner='x'*97), dict(owner='local\n'),
                           dict(boot_id='a'*24+'\n'), dict(generation=2**64)]:
                reject('invalid coordinator identity', dict(record, coordinator=dict(record['coordinator'], **fields)))
            reject('invalid instance', dict(record, instance='a'*24+'\n'))
        offline = client['routing_policy']
        assert offline['classifier'] == 'swarm/task-v2' and offline['policy_version'] == 'native/6'
        assert all(offline[role][field] == 'unknown' for role in ('controller', 'worker') for field in ('provider', 'model', 'protocol'))
        configured = dict(offline, controller=dict(offline['controller'], provider='acme', model='acme/org/reason:3', protocol='responses'),
                          worker=dict(offline['worker'], provider='acme', model='acme/worker_2', protocol='chat/completions'))
        validator.validate(dict(client, routing_policy=configured))
        for role in ('controller', 'worker'):
            reject('empty binding with protocol', dict(client, routing_policy=dict(offline, **{role: dict(offline[role], protocol='responses')})))
            reject('configured binding without protocol', dict(client, routing_policy=dict(configured, **{role: dict(configured[role], protocol='unknown')})))
        reject('controller protocol', dict(client, routing_policy=dict(configured, controller=dict(configured['controller'], protocol='chat/completions'))))
        for protocol in ('responses', 'messages'):
            binding = dict(configured['worker'], provider='deepseek', model='deepseek/work', protocol=protocol)
            validator.validate(dict(client, routing_policy=dict(configured, worker=binding)))
        validator.validate(dict(client, routing_policy=dict(configured, worker=dict(configured['worker'], provider='a', model='a/' + 'b'*126))))
        reject('missing policy version', dict(client, routing_policy={k:v for k,v in configured.items() if k != 'policy_version'}))
        for key, bad in [('policy_version', 'native/5'), ('effort', 'high'), ('controller', offline['controller']),
                         ('classifier', 'vendor/rank'), ('classifier', 'unknown'), ('worker', 'acme/worker')]:
            reject(key, dict(client, routing_policy=dict(configured, **{key:bad})))
        for bad in ['a/' + 'b'*127, 'unknown/a', 'group/x', 'UnKnOwN/x', 'GrOUP/x', 'provider/unknown', 'vendor/.agent', 'vendor//model', 'vendor/model\n', '供应商/model']:
            bad_binding = dict(configured['worker'], model=bad, provider=bad.partition('/')[0])
            reject('invalid worker model', dict(client, routing_policy=dict(configured, worker=bad_binding)))
        for change in [dict(agent='codex'), dict(protocol='messages'), dict(protocol='invalid'), dict(provider='unknown'), dict(extra=True)]:
            bad_binding = dict(configured['worker'], **change)
            reject('invalid worker binding', dict(client, routing_policy=dict(configured, worker=bad_binding)))
        reject('admin/client fields mixed', dict(client, workers=1))
        reject('running as text', dict(admin, running='true'))
        reject('health leaking a credential', dict(client, token='sentinel'))
        reject('wrong protocol', dict(client, protocol='swarm/5'))
        reject('error leaking context', dict(error, context='sentinel'))
        reject('empty receipt', dict(receipt, operation_id=''))
        reject('turn without identity', dict(page, items=[{}]))
        reject('unexpected turn data', dict(page, items=[dict(page['items'][0], private='sentinel')]))
        call = dict(kind='worker', node='local', turn=1, request_index=1, attempt_for_task=1,
                    task_index=1, attempt_index=2, revision=1, attempt_status='done', attempt_ms=None,
                    policy_fingerprint='a' * 64, requested_model='deepseek/deepseek-flash',
                    agent='jcode', provider='deepseek', protocol='chat/completions',
                    sent_model='deepseek/deepseek-flash', served_model='deepseek-flash',
                    requested_effort='auto', target_effort='medium', sent_effort='high', effort_reason='acceptance',
                    mapped_effort='high', reported_effort='unknown', reasoning_tokens=None, evidence_source='mapped',
                    effective_effort='unknown', http_status=200, reported_tokens=None, reported_usd=None)
        validator.validate(dict(evidence, calls=[call]))
        for protocol in ('responses', 'messages'):
            validator.validate(dict(evidence, calls=[dict(call, protocol=protocol)]))
        for protocol in ('unknown', 'other'):
            reject('invalid wire protocol', dict(evidence, calls=[dict(call, protocol=protocol)]))
        reject('wrong messages provider', dict(evidence, calls=[dict(call, protocol='messages', provider='vendor',
               requested_model='vendor/test', sent_model='vendor/test', mapped_effort='medium', sent_effort='medium')]))
        for field in ('agent', 'provider', 'protocol', 'requested_model', 'mapped_effort', 'reported_effort', 'reasoning_tokens', 'evidence_source'):
            reject('missing ' + field, dict(evidence, calls=[{k:v for k,v in call.items() if k != field}]))
        for change in (dict(reasoning_tokens=0, evidence_source='usage'),
                       dict(reported_effort='medium', reasoning_tokens=20, evidence_source='reported'),
                       dict(reported_effort='medium', effective_effort='low', reasoning_tokens=20, evidence_source='confirmed')):
            validator.validate(dict(evidence, calls=[dict(call, **change)]))
            reject('source precedence', dict(evidence, calls=[dict(call, **(change | {'evidence_source':'mapped'}))]))
        for change in (dict(mapped_effort='low'), dict(evidence_source='reported'), dict(reasoning_tokens=-1, evidence_source='usage'),
                       dict(reasoning_tokens=True, evidence_source='usage'), dict(reported_effort='auto', evidence_source='reported'),
                       dict(reported_effort='high', evidence_source='reported', failure='response_empty'),
                       dict(reasoning_tokens=1, evidence_source='usage', http_status=429)):
            reject('inconsistent reasoning evidence', dict(evidence, calls=[dict(call, **change)]))
        for change in (dict(effective_effort='private'), dict(effective_effort='auto'),
                       dict(effective_effort='low', evidence_source='confirmed', http_status=429), dict(effective_effort='low', evidence_source='confirmed', failure='response_empty'),
                       dict(effective_effort='low', evidence_source='confirmed', sent_model='unknown'), dict(effective_effort='low', evidence_source='confirmed', served_model='unknown')):
            reject('invalid service effort receipt', dict(evidence, calls=[dict(call, **change)]))
        reject('missing effort reason', dict(evidence, calls=[{k:v for k,v in call.items() if k != 'effort_reason'}]))
        for reason, target, deepseek, compatible in [('bounded', 'low', 'low', 'low'), ('acceptance', 'medium', 'high', 'medium'),
                                                      ('wide_scope', 'max', 'max', 'xhigh'), ('dependencies', 'high', 'high', 'high'),
                                                      ('cross_file', 'high', 'high', 'high'), ('complex_goal', 'high', 'high', 'high'),
                                                      ('revision', 'high', 'high', 'high'), ('candidate', 'high', 'high', 'high')]:
            for role in ('controller', 'worker'):
                for model, sent in [('deepseek/deepseek-flash', deepseek), ('openai/gpt-test', compatible), ('acme/org/model', compatible)]:
                    valid = dict(call, kind=role, requested_model=model, sent_model=model, provider=model.partition('/')[0],
                                 agent='codex' if role == 'controller' else 'jcode',
                                 protocol='responses' if role == 'controller' else 'chat/completions',
                                 served_model=model.split('/', 1)[1], target_effort=target, sent_effort=sent,
                                 mapped_effort=sent, effort_reason=reason)
                    validator.validate(dict(evidence, calls=[valid]))
                    wrong = 'medium' if sent != 'medium' else 'high'
                    reject('mismatched mapped effort', dict(evidence, calls=[dict(valid, sent_effort=wrong, mapped_effort=wrong)]))
                    reject('mismatched reason', dict(evidence, calls=[dict(valid, target_effort='medium' if target != 'medium' else 'high')]))
        unavailable = dict(call, http_status=0, sent_model='unknown', sent_effort='unknown', served_model='unknown',
                           mapped_effort='unknown', evidence_source='unknown', failure='gateway unavailable')
        validator.validate(dict(evidence, calls=[unavailable]))
        validator.validate(dict(evidence, calls=[dict(unavailable, mapped_effort='high', evidence_source='mapped')]))
        reject('wrong pre-send mapping', dict(evidence, calls=[dict(unavailable, mapped_effort='medium', evidence_source='mapped')]))
        reject('missing sent effort after response', dict(evidence, calls=[dict(call, sent_effort='unknown')]))
        for key, bad in [('sent_effort', 'high'), ('effective_effort', 'high'), ('reported_tokens', 1), ('reported_usd', 1)]:
            reject('unobserved response reported ' + key, dict(evidence, calls=[dict(unavailable, **{key: bad})]))
        for key, bad in [('classifier_status', 429), ('effort_reason', 'unknown'), ('effort_reason', 'private'),
                         ('http_status', '200'), ('turn', 2), ('request_index', 0), ('effective_effort', None),
                         ('raw_request_id', 'sentinel'), ('reported_tokens', -1)]:
            reject(key, dict(evidence, calls=[dict(call, **{key: bad})]))
        assert len(cli('list')) == 1
    def diagnostic(report):
        validator.validate(report)
        reject('wrong diagnostic version', dict(report, version='4.0.0-alpha.6'))
        reject('contradictory diagnostic verdict', dict(report, ok=not report['ok']))
        reject('unknown diagnostic field', dict(report, private='sentinel'))
        if report.get('nodes'):
            optional = [dict(c, required=False) if c['name'] == 'ssh' else c for c in report['checks']]
            reject('remote without mandatory SSH', dict(report, checks=optional))
        if report.get('route_available') is False:
            reject('failed route with fingerprint', dict(report, routing=dict(report['routing'], policy_fingerprint='a'*64)))
        if report['check'] != 'doctor' or not report['ok']:
            return
        reject('missing tool path field', {k: v for k, v in report.items() if k != 'git'})
        route = report['routing']
        custom = dict(route, controller=dict(route['controller'], provider='vendor', expected_model='vendor/team/model:2'))
        validator.validate(dict(report, routing=custom))
        reject('ready without model', dict(report, routing=dict(route, worker=dict(route['worker'], expected_model='unknown'))))
        for key, value in [('classifier_configured', True), ('provider_version', 'native/5'),
                           ('effort', 'high'), ('classifier', 'other')]:
            reject(key, dict(report, routing=dict(route, **{key: value})))
        for role in ('controller', 'worker'):
            for key, value in [('agent', 'other'), ('protocol', 'wrong'), ('provider', 'unknown'), ('expected_model', 'other'), ('status', 'unknown'),
                               ('reasoning_levels', []), ('reasoning_levels', ['low', 'low']),
                               ('reasoning_levels', ['high\n']), ('reasoning_levels', ['\u3000high'])]:
                binding = dict(route[role], **{key: value})
                reject(f'{role}.{key}={value!r}', dict(report, routing=dict(route, **{role: binding})))
        probes = report['route_checks']
        reject('external probe', dict(report, route_checks=[dict(probes[0], stage='classifier'), *probes]))
        reject('incomplete probes', dict(report, route_checks=probes[:-1]))
        reject('duplicate provider probe', dict(report, route_checks=[*probes[:-1], probes[0]]))
        reject('reordered probes', dict(report, route_checks=probes[::-1]))
        for key, value in [('elapsed_ms', -1), ('code', 'cli_failed'), ('debug', 'sentinel')]:
            reject(key, dict(report, route_checks=[*probes[:-1], dict(probes[-1], **{key: value})]))
        tools = report['checks']
        reject('missing tool', dict(report, checks=tools[1:]))
        reject('duplicate tool', dict(report, checks=[*tools[:-1], tools[0]]))
        reject('mandatory tool absent', dict(report, checks=[dict(name='git', required=True, available=False), *tools[1:]]))

    check_diagnostics(exe, validate=diagnostic)
    assert not invalid, f'Schema accepted: {invalid}'
    print('PASS: six public envelopes, admin and scoped health, model call redaction and malformed fields')


if __name__ == '__main__':
    if not __debug__:
        raise SystemExit('Python assertions must be enabled')
    check(binary(sys.argv[1] if len(sys.argv) > 1 else None))
