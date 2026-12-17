"""Exercises the actual scoped MCP processes, not a live Orca or Multica account."""
import json
import subprocess


def verify_mcp(ctl, env, rid):
    def tool(source, name, **arguments):
        messages = [dict(jsonrpc='2.0', id=1, method='initialize', params={'protocolVersion':'2025-06-18'}),
                    dict(jsonrpc='2.0', method='notifications/initialized'),
                    dict(jsonrpc='2.0', id=2, method='tools/list'),
                    dict(jsonrpc='2.0', id=3, method='tools/call', params=dict(name=name,arguments=arguments))]
        raw=subprocess.check_output([ctl,'demo-mcp',source,'lab'],env=env,text=True,timeout=10,
                                     input=''.join(json.dumps(m)+'\n' for m in messages))
        replies=[json.loads(line)['result'] for line in raw.splitlines()]
        assert {t['name'] for t in replies[1]['tools']}=={'demo_status','demo_start'}
        return replies[-1]

    for source in ['orca','multica']:
        assert tool(source,'demo_status',conversation='alpha')['isError']
        assert tool(source,'swarm_run',project='other',goal='blocked',key='blocked')['isError']
        assert tool(source,'demo_start',conversation='alpha',project='other')['isError']
        subprocess.check_output([ctl,'demo-session',source,'lab','alpha','attach',rid],env=env,timeout=10)
        view=json.loads(tool(source,'demo_start',conversation='alpha')['content'][0]['text'])
        assert view['run_id']==rid and view['verified']
        newer=json.loads(tool(source,'demo_status',conversation='alpha',after=str(view['cursor']))['content'][0]['text'])
        assert newer['events']==[] and newer['run_id']==rid
        assert tool(source,'demo_status',conversation='beta')['isError']
    print('PASS: Orca + Multica scoped MCP, explicit join, deny unknown tools and arguments, event resume')
