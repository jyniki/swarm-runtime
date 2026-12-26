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
    schema = json.loads((Path(__file__).resolve().parents[1] / 'docs/swarm-4-schema.json').read_text())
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
        headers = {'Authorization': 'Bearer ' + settings['token'], 'X-Swarm-Protocol': 'swarm/4',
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
        client = health('swarm/4', 200)
        error = health('swarm/3', 409)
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
            for other in ('4.0.0-alpha.2', '4.0.0-alpha.4'):
                reject('wrong runtime version', dict(record, version=other))
        offline = client['routing_policy']
        assert offline['classifier'] == 'swarm/task-v1' and offline['policy_version'] == 'native/3'
        assert all(offline[key] == 'unknown' for key in ('controller_model', 'worker_model'))
        configured = dict(offline, controller_model='acme/org/reason:3', worker_model='acme/worker_2')
        validator.validate(dict(client, routing_policy=configured))
        validator.validate(dict(client, routing_policy=dict(configured, worker_model='a/' + 'b'*126)))
        reject('missing policy version', dict(client, routing_policy={k:v for k,v in configured.items() if k != 'policy_version'}))
        for key, bad in [('policy_version', 'native/2'), ('effort', 'high'), ('controller_model', 'unknown'),
                         ('classifier', 'vendor/rank'), ('classifier', 'unknown'), ('worker_model', 'a/' + 'b'*127),
                         ('worker_model', 'GrOUp/a'), ('worker_model', 'provider/unknown'), ('worker_model', 'vendor/.agent'),
                         ('worker_model', 'vendor//model'), ('worker_model', 'vendor/model\n'), ('worker_model', '供应商/model')]:
            reject(key, dict(client, routing_policy=dict(configured, **{key:bad})))
        reject('admin/client fields mixed', dict(client, workers=1))
        reject('running as text', dict(admin, running='true'))
        reject('health leaking a credential', dict(client, token='sentinel'))
        reject('wrong protocol', dict(client, protocol='swarm/3'))
        reject('error leaking context', dict(error, context='sentinel'))
        reject('empty receipt', dict(receipt, operation_id=''))
        reject('turn without identity', dict(page, items=[{}]))
        reject('unexpected turn data', dict(page, items=[dict(page['items'][0], private='sentinel')]))
        call = dict(kind='worker', node='local', turn=1, request_index=1, attempt_for_task=1,
                    task_index=1, attempt_index=2, revision=1, attempt_status='done', attempt_ms=None,
                    policy_fingerprint='a' * 64, requested_model='group/swarm-worker',
                    sent_model='deepseek/deepseek-flash', served_model='deepseek-flash',
                    requested_effort='auto', target_effort='medium', sent_effort='high', effort_reason='acceptance',
                    effective_effort='unknown', http_status=200, reported_tokens=None, reported_usd=None)
        validator.validate(dict(evidence, calls=[call]))
        validator.validate(dict(evidence, calls=[dict(call, effective_effort='low')]))
        for change in (dict(effective_effort='private'), dict(effective_effort='auto'),
                       dict(effective_effort='low', http_status=429), dict(effective_effort='low', failure='response_empty'),
                       dict(effective_effort='low', sent_model='unknown'), dict(effective_effort='low', served_model='unknown')):
            reject('invalid service effort receipt', dict(evidence, calls=[dict(call, **change)]))
        reject('missing effort reason', dict(evidence, calls=[{k:v for k,v in call.items() if k != 'effort_reason'}]))
        for reason, target, sent in [('bounded', 'low', 'low'), ('acceptance', 'medium', 'high'),
                                     ('wide_scope', 'xhigh', 'max'), ('dependencies', 'high', 'high'),
                                     ('cross_file', 'high', 'high'), ('complex_goal', 'high', 'high'),
                                     ('revision', 'high', 'high'), ('candidate', 'high', 'high')]:
            valid = dict(call, target_effort=target, sent_effort=sent, effort_reason=reason)
            validator.validate(dict(evidence, calls=[valid]))
            controller = dict(valid, kind='controller', requested_model='group/swarm-controller', sent_effort=target)
            validator.validate(dict(evidence, calls=[controller]))
            reject('mismatched worker effort', dict(evidence, calls=[dict(valid, sent_effort='medium')]))
            reject('mismatched controller effort', dict(evidence, calls=[dict(controller, sent_effort='max')]))
            reject('mismatched reason', dict(evidence, calls=[dict(valid, target_effort='medium' if target != 'medium' else 'high')]))
        unavailable = dict(call, http_status=0, sent_model='unknown', sent_effort='unknown', served_model='unknown', failure='gateway unavailable')
        validator.validate(dict(evidence, calls=[unavailable]))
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
        reject('wrong diagnostic version', dict(report, version='4.0.0-alpha.2'))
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
        custom = dict(route, controller=dict(route['controller'], expected_model='vendor/team/model:2'))
        validator.validate(dict(report, routing=custom))
        reject('ready without model', dict(report, routing=dict(route, worker=dict(route['worker'], expected_model='unknown'))))
        for key, value in [('classifier_configured', True), ('provider_version', 'native/2'),
                           ('effort', 'high'), ('stays', 'session'), ('classifier', 'other')]:
            reject(key, dict(report, routing=dict(route, **{key: value})))
        for role in ('controller', 'worker'):
            for key, value in [('group', 'other'), ('expected_model', 'other'), ('status', 'unknown'),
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
