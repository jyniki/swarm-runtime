GOAL = (
    "In exactly two parallel, independent Python tasks, one file per task, "
    "accept a list of signed integer pairs (tuples or two-element lists, possibly mixed) in both functions. "
    "Implement intervals.py: normalize(pairs) requires start < end. Raise ValueError for equal or reversed endpoints "
    "for both pair types, e.g. (1,1), (3,2), [1,1], [3,2]. Sort and merge overlapping and touching half-open intervals. "
    "Always return a list of tuples: [] for empty, [[1,2]] gives [(1,2)], [(2,4),[1,2]] gives [(1,4)]. "
    'Implement serialize.py: serialize(pairs) returns a string joining pairs in input order, e.g. [(-1,2),(5,7)] becomes "-1:2,5:7" with no spaces, [] becomes "". '
    "Each task must include its complete function spec and use write exactly once for its own file. "
    "No imports or other files. Runtime runs verify.py separately. Review the patch, checks and recorded jcode_write_calls."
)
ACCEPTANCE = "All verify.py checks pass, only two requested files change."
VERIFY = """try:
    step = 'imports'
    from intervals import normalize
    from serialize import serialize
    step = 'empty_input'
    assert normalize([])==[] and serialize([])==''
    step = 'single_list_to_tuple'
    assert normalize([[1,2]])==[(1,2)]
    step = 'sort_disjoint_lists'
    assert normalize([[5,7],[-1,2]])==[(-1,2),(5,7)]
    step = 'merge_mixed_pairs'
    assert normalize([(2,4),[1,2],[6,8]])==[(1,4),(6,8)]
    step = 'overlap_and_touch'
    assert normalize([(4,8),(1,2),(1,3),(3,4)])==[(1,8)]
    step = 'serialize_input_order'
    assert serialize([[5,7],(-1,2)])=='5:7,-1:2'
    step = 'serialize_normalized'
    assert serialize(normalize([(1,2),(-4,-1),(4,9),(3,7)]))=='-4:-1,1:2,3:9'
    assert serialize(normalize([(5,8),(2,3),(1,2),(6,9)]))=='1:3,5:9'
    for step, pair in [('reject_reversed_tuple',(3,2)), ('reject_empty_tuple',(1,1)),
                       ('reject_reversed_list',[3,2]), ('reject_empty_list',[1,1])]:
        try: normalize([pair])
        except ValueError: pass
        else: raise AssertionError('invalid interval accepted')
except Exception:
    print('check failed:', step)
    raise
print('verified')
"""


REPAIR_FEEDBACK = "Correction required by verify.py: serialize(pairs, separator=',') must accept the optional keyword separator, used instead of comma between pairs. Preserve all other behavior."
REPAIR_CHECK = f"""try:
    assert serialize([(1,2),(3,4)], separator='|')=='1:2|3:4'
except (TypeError, AssertionError):
    print({REPAIR_FEEDBACK!r})
    raise
"""


def verify_evidence(row, report):
    assert report["calls"] and all(c.get("http_status") == 200 and not c.get("failure") for c in report["calls"])
    assert report.get("schema") == "swarm/6" and report["run_id"] == row["id"]
    assert report["goal_id"] == row["goal"]["id"] and report["goal_revision"] == row["goal"]["revision"]
    assert report["state"] == row["state"] and report["revision"] == row["revision"]
    assert report["base"] == row["request"]["base"]
    assert report["delivery_hash"] and report["delivery_hash"] == row["goal"]["delivery_hash"]
    assert report["configured_checks_passed"] and row["goal"]["verified"]


def verify_demo_writes(workers):
    files = []
    for worker in workers:
        result = worker["result"]
        count = result.get("jcode_write_calls")
        assert type(count) is int and count == 1, "expected one confirmed write per worker"
        assert len(result.get("files") or []) == 1, "each write must produce one file"
        files.extend(result["files"])
    assert sorted(files) == ["intervals.py", "serialize.py"], "wrong write targets"


def check_failure(attempt):
    if attempt.get("failure_class") != "check_failed":
        return None
    output = attempt["result"].get("text", "").strip()
    if output == "verify: " + REPAIR_FEEDBACK:
        return "optional_separator"
    prefix = "verify: check failed: "
    label = output.removeprefix(prefix)
    if output.startswith(prefix) and label in {
        "imports", "empty_input", "single_list_to_tuple", "sort_disjoint_lists", "merge_mixed_pairs",
        "overlap_and_touch", "serialize_input_order", "serialize_normalized",
        "reject_reversed_tuple", "reject_empty_tuple", "reject_reversed_list", "reject_empty_list",
    }:
        return label
    return "unknown"


def verify_routes(attempts, calls, policy):
    assert policy['provider_version'] == 'native/8' and policy['classifier'] == 'swarm/task-v3'
    assert 'classifier_configured' not in policy
    targets = dict(bounded='low', acceptance='medium', dependencies='high', cross_file='high', wide_scope='max',
                   complex_goal='high', revision='high', candidate='high')
    deepseek = dict(low='low', medium='high', high='high', max='max')
    compatible = dict(low='low', medium='medium', high='high', max='xhigh')
    report_levels = ('unknown', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent')
    decisions = {}
    requests = {}
    for role, agent in [('controller', 'codex'), ('worker', 'jcode')]:
        binding = policy[role]
        provider, _, identifier = binding['expected_model'].partition('/')
        assert provider and identifier and provider.lower() not in ('unknown', 'group') and identifier != 'unknown', f"{role}: model binding"
        assert binding.get('provider') == provider and binding.get('agent') == agent, f"{role}: provider binding"
        allowed = ('responses',) if role == 'controller' else ('responses', 'chat/completions', 'messages')
        assert binding.get('protocol') in allowed, f"{role}: protocol binding"
        assert binding['protocol'] != 'messages' or provider == 'deepseek', f"{role}: messages provider"
    expected = {
        i: ("worker" if a["kind"] == "worker" else "controller", a["node"])
        for i, a in enumerate(attempts, 1) if a["kind"] != "integration"
    }
    assert {c["attempt_index"] for c in calls} == set(expected), "incomplete model attempt coverage"
    for c in calls:
        index = c["attempt_index"]
        assert type(index) is int, "invalid attempt index"
        role, node = expected[index]
        label = f"attempt {index} ({role})"
        assert (c["kind"], c["node"]) == (role, node), f"{label}: attribution"
        assert c["http_status"] == 200 and not c.get("failure"), f"{label}: request failed"
        assert c["policy_fingerprint"] == policy["policy_fingerprint"], f"{label}: policy"
        assert c["sent_model"] == policy[role]["expected_model"], f"{label}: sent_model"
        assert c.get('requested_model') == c['sent_model'], f"{label}: requested_model"
        for field in ('provider', 'agent', 'protocol'):
            assert c.get(field) == policy[role][field], f"{label}: {field}"
        assert c["served_model"] in (c["sent_model"], c["sent_model"].partition("/")[2]), f"{label}: unverified served_model"
        assert 'classifier_status' not in c and type(c.get('turn')) is int and c['turn'] == 1, f"{label}: expected a single internal turn"
        reason = c.get('effort_reason')
        assert isinstance(reason, str) and reason in targets, f"{label}: effort_reason"
        target = targets[reason]
        sent = (deepseek if c['sent_model'].startswith('deepseek/') else compatible)[target]
        assert c.get('target_effort') == target and c.get('sent_effort') == sent, f"{label}: effort mismatch"
        assert 'effective_effort' not in c and 'evidence_source' not in c, f"{label}: obsolete evidence"
        assert c.get('mapped_effort') == sent, f"{label}: mapped_effort"
        assert c.get('reported_effort') in report_levels, f"{label}: reported_effort"
        tokens = c.get('reasoning_tokens')
        assert 'reasoning_tokens' in c and (tokens is None or type(tokens) is int and tokens >= 0), f"{label}: reasoning_tokens"
        issue = c.get('effort_issue')
        assert issue in ('none', 'conflicting_reports', 'invalid_report', 'invalid_usage'), f"{label}: effort_issue"
        total = c.get('reported_tokens')
        assert total is None or type(total) is int and total >= 0 and (tokens is None or tokens <= total), f"{label}: reported_tokens"
        reported = c['reported_effort']
        if c['protocol'] == 'messages':
            assert reported == 'unknown' and issue in ('none', 'invalid_usage'), f"{label}: messages effort report"
        if issue in ('conflicting_reports', 'invalid_report'):
            assert reported == 'unknown', f"{label}: invalid reported_effort"
        if issue == 'invalid_usage':
            assert tokens is None, f"{label}: invalid reasoning_tokens"
        if issue == 'conflicting_reports' or reported not in ('unknown', sent):
            source = 'conflict'
        elif reported != 'unknown':
            source = 'reported'
        else:
            source = 'observed' if tokens else 'sent'
        assert c.get('verification') == source, f"{label}: verification"
        assert decisions.setdefault(index, reason) == reason, f"{label}: changed decision across tool requests"
        requests[index] = requests.get(index, 0) + 1
        assert type(c.get('request_index')) is int and c['request_index'] == requests[index], f"{label}: request order"
