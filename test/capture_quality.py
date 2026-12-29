"""QA06b. Physical capture admission for every registered filesystem."""
from copy import deepcopy
import json

from capture import recorded, proof, VERIFY
from fsranges import evidence, reject
from restart import Job


def verify_capture(parent, baseline, graph, bounds, logical, flags, validate):
    driver = parent.args[1]
    spec = recorded(graph)
    expected = proof(spec)
    total = sum(x["read"]["length"] for x in expected)
    job = Job(parent.exe, None, parent.root/"captures", spec, parent.args)
    listing = job.plan(*flags, VERIFY, "--list-only", "--save-index")
    index = job.call("run", listing)["index_id"]
    saved = job.preserve(listing)
    assert saved[0]["capture_matches"] == expected
    assert saved[0]["verified_members"] == baseline["verified_members"]
    plan = job.plan(*flags, VERIFY, "--from-index", index)
    summary = job.call("run", plan)
    report = job.report(plan)
    assert summary == report["summary"] and summary["reused_index"] == index
    assert report["capture_matches"] == expected
    assert report["verified_members"] == baseline["verified_members"]
    assert summary["read_bytes"] == baseline["summary"]["read_bytes"]+total
    actual = validate(job, plan, report)
    now = evidence(spec, bounds, report, actual)
    assert summary["written"] == baseline["summary"]["written"] == sum(now)
    assert [x["sha256"] for x in report["receipts"]] == [x["sha256"] for x in baseline["receipts"]]
    complete = job.preserve(plan)

    # The digest of a selected logical member is not a valid physical
    # capture of the wider window. Shift one at a time, including attachments.
    for i, row in enumerate(spec["members"]):
        view, = (v for v in spec["views"] if v["inputs"] == [row["id"]])
        name = "data"
        if view["id"] != spec["target"]:
            name, = (v["id"] for v in spec["attachments"] if v["view"] == view["id"])
        pin = logical[name][0]
        assert pin != row["capture"]["sha256"]
        bad = deepcopy(spec)
        bad["members"][i]["capture"]["sha256"] = pin
        job.spec.write_text(json.dumps(bad))
        refused = job.plan(*flags, VERIFY)
        reject(job, refused, refused["id"], "physical member "+row["id"]+" differs from capture")
        assert not (job.work/("job-"+refused["id"])/"state.json").exists()
    # A changed batch and removing all pins are independent mismatches,
    # even when every selected file, source path and input digest agrees.
    other = deepcopy(spec)
    for row in other["members"]:
        row["capture"]["batch"] = "trial-04"
    for proposal, opts in ((other, (VERIFY,)), (graph, ())):
        job.spec.write_text(json.dumps(proposal))
        different = job.plan(*flags, *opts, "--from-index", index)
        reject(job, different, different["id"], "incompatible filesystem index scope")
    assert saved == job.preserve(listing) and complete == job.preserve(plan)
    print("QA06b driver", driver, "members", len(expected), "files", len(actual),
          "bytes", sum(now), "physical", total, "blocked", len(expected)+2, flush=True)
