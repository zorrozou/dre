"""Use only fresh regular files on the dedicated remote lab."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json, os, struct, sys

from acceptance import cli, digest, run_job
from lucene import make
from rawleaves import METHOD, OLD, without_parents
from rawtree import BASE, fixture, leaf, put, prior
from restart import Job, compare

ZERO=["--orphan-gap-policy","zero-hypothesis"]
REJECT=["--orphan-gap-policy","reject"]


def sample(n):
    disk,body=fixture(n)
    put(disk,n,4,bytes(n))
    put(disk,n,1,leaf(n,[(0,19,1),(2,12,1)]))
    return disk,body


def run(exe,disk,n,opts,files):
    with TemporaryDirectory() as d:
        s,c,r=run_job(exe,Path(d),disk,[*METHOD,"--prior-block-size",n,*opts])
        assert sorted(x["sha256"] for x in r)==sorted(map(digest,files)),(s,c[:1])
        return s,c,r


def check(s,c,r,body,assumed):
    assert s["status"]=="partial" and s["hypotheses_delivered"]==1
    assert s["written"]==len(body) and s["inferred_zero_bytes"]==assumed
    [a],[rec]=c,r
    assert a["grade"]==a["disposition"]=="hypothesis" and rec["file"].endswith(".hypothesis.bin")
    assert a["inferred_zero_bytes"]==rec["inferred_zero_bytes"]==assumed
    assert a["hypothesis_sha256"]==rec["sha256"]==digest(body) and rec["verified"]
    assert a["readable"]==len(body)-assumed
    assert "stream_check" not in a
    for key in (a["content"],a["file"]["runs"]):
        assert sum(x["length"] for x in key if x["state"]=="inferred_zero")==assumed
        for x in key:
            if x["state"]=="inferred_zero":
                assert not x.get("physical") and not x.get("member") and "hypothesis" in x["reason"]
    proof=[z for z in a["evidence"] if z["check"]=="Lucene envelope"]
    assert len(proof)==1 and proof[0]["result"]=="conditional"


def limits(exe,legacy):
    for n in (1024,2048,4096,8192,16384,32768,65536):
        disk,body=sample(n)
        for opt in ([],["--allow-partial"],REJECT):
            assert not run(exe,disk,n,opt,[])[1]
        check(*run(exe,disk,n,ZERO,[body]),body,n)
        exact=[*ZERO,"--max-chain-depth",2,"--max-chain-states",2,"--max-inferred-gap-count",1,"--max-inferred-gap-bytes",n]
        s,c,r=run(exe,disk,n,[*exact,"--check-stream","lucene","--match-sha256",digest(body)],[body])
        check(s,c,r,body,n)
        assert s["digest_checks"]==s["digest_matches"]==1
        assert c[0]["content"][1]["state"]=="known_zero"
        assert c[0]["content"][3]["state"]=="inferred_zero"
        for more in (["--match-sha256",digest(b"not the original")],["--directory","unknown"],["--gap",f"{12*n+197}:1"]):
            run(exe,disk,n,[*ZERO,"--allow-partial",*more],[])
        if legacy:
            assert prior(legacy,disk,n,extra=OLD)[1]==[]
            assert prior(legacy,disk,n,extra=[*OLD,*ZERO])[1]==[body]
        # A complete, parent-proven tree or a chain without gaps must remain
        # a normal result even in exploratory mode.
        normal,original=fixture(n)
        s,[a],[rec]=run(exe,normal,n,ZERO,[original])
        assert a["grade"]=="mapped" and a["readable"]==len(original) and "inferred_zero_bytes" not in rec
        assert "hypotheses_delivered" not in s and not rec["file"].endswith(".hypothesis.bin")
    print("ET07 zero policy 7 sizes, independent digests, logical zero distinctions, real read gap, no inferred release by partial flag",flush=True)


def obscure_footer(exe):
    n=1024
    # Find a file whose final checksum byte happens to be zero. A missing
    # byte must not be manufactured to make this candidate valid.
    for x in range(32768):
        body=make(b"BlockTreeTermsDict",9,struct.pack(">I",x)+b"a"*(n+1-47))
        if body[-1:]==b"\0":
            break
    assert len(body)==n+1 and body[-1:]==b"\0"
    image=bytearray(n*8)
    put(image,n,1,leaf(n,[(0,5,1)]))
    put(image,n,2,leaf(n,[(2,7,1)]))
    put(image,n,5,body[:n])
    assert not run(exe,image,n,[*ZERO,"--match-sha256",digest(body)],[])[1]
    print("ET07 declined a checksum completed by an assumed byte",flush=True)


def sparse(exe,legacy):
    disk,body,blocks,pages=without_parents(False)
    n=4096
    inferred=(len(pages)-1)*n
    assert not run(exe,disk,n,[],[])[1]
    s,c,r=run(exe,disk,n,ZERO,[body])
    check(s,c,r,body,inferred)
    spans=c[0]["content"]
    assert [p["physical"] for p in spans if p["state"]=="data"]==blocks
    actual=[p["offset"] for p in spans if p["state"]=="inferred_zero"]
    expected=[struct.unpack_from("<I",disk,pos+12)[0]*n-n for pos in pages[1:]]
    assert actual==expected
    assert sum(p["length"] for p in spans if p["state"]=="known_zero")==1535*n-inferred
    if legacy:
        assert prior(legacy,disk,n,extra=OLD)[1]==[]
        assert prior(legacy,disk,n,extra=[*OLD,*ZERO])[1]==[body]
    print("ET07 sparse kernel mapping",len(body),len(blocks),"data ranges",len(pages),"leaves",
          len(actual),"hypotheses",inferred,"bytes",s["read_bytes"],"read, reference",bool(legacy),flush=True)


def stale_evidence(j,p,ref):
    from restart import encoded,snapshot
    path=j.work/("job-"+p["id"])/"state.json"
    original=path.read_bytes()
    outputs=snapshot(j.output(p))
    assert digest(encoded(json.loads(original)["body"]))==json.loads(original)["digest"]
    for label in ("summary","receipt","grade","size","map","proof","rendering","path"):
        wrapper=json.loads(original)
        report=wrapper["body"]["report"]
        a=report["candidates"][0]
        if label=="summary":
            del report["summary"]["hypotheses_delivered"]
        if label=="receipt":
            report["receipts"][0]["inferred_zero_bytes"]-=1
        if label=="grade":
            a.update(grade="mapped",disposition="mapped",readable=a["file"]["size"])
        if label=="size":
            a["readable"]+=1
        if label=="map":
            a["file"]["runs"][3]["state"]="known_zero"
        if label=="proof":
            a["content"][3]["state"]="known_zero"
        if label=="rendering":
            a["hypothesis_sha256"]=digest(b"unrelated")
        if label=="path":
            report["receipts"][0]["file"]=a["id"]+".bin"
        wrapper["digest"]=digest(encoded(wrapper["body"]))
        path.write_bytes(encoded(wrapper))
        try:
            j.call("resume",p,fail=True)
            assert snapshot(j.output(p))==outputs
        finally:
            path.write_bytes(original)
    j.call("resume",p)
    compare(j.report(p),ref)
    print("ET07 eight inconsistent conditional checkpoints blocked, untouched output and original checkpoint resumed",flush=True)


def isolation(exe,worker):
    n=4096
    data,body=sample(n)
    with TemporaryDirectory() as d:
        root=Path(d)
        source=root/"input";source.write_bytes(data);source.chmod(0o400)
        spec=dict(members=[dict(id="data",path=str(source))],target="data")
        opts=[*METHOD,"--prior-block-size",n]
        j=Job(exe,worker,root/"control",spec,opts)
        for bad in (["--orphan-gap-policy","guess"],[*ZERO,*ZERO],["--max-inferred-gap-count",1],
                    [*ZERO,"--max-inferred-gap-bytes",0],["--max-chain-depth",65537],
                    ["--max-chain-states",-1],["--max-chain-edge-checks",0],
                    ["--max-chain-states",1,"--max-chain-states",2]):
            cli(exe,"plan","--storage",j.spec,"--work",j.work,"--output",j.out,*opts,*bad,fail=True)
        for bad in (BASE,["--driver","ext4"],["--driver","xfs"]):
            cli(exe,"plan","--storage",j.spec,"--work",j.work,"--output",j.out,*bad,"--prior-block-size",n,*ZERO,fail=True)
        p=j.plan(*ZERO,"--save-index")
        assert "+prior-chains/" in p["algorithm"] and p["request"]["prior_chain"]["gap_policy"]=="zero-hypothesis"
        denied=j.plan(*REJECT,"--save-index")
        cli(exe,"run","--plan",j.root/(p["id"]+".json"),"--approve",denied["id"],fail=True)
        assert not list(j.out.iterdir()) and not list(j.work.iterdir())
        j.call("run",p)
        ref=j.report(p)
        check(ref["summary"],ref["candidates"],ref["receipts"],body,n)
        tree=cli(exe,"query","--work",j.work,"--job",p["id"],"--tree","--unplaced")
        [item]=tree["targets"]
        assert item["inferred_zero_bytes"]==item["single"]["inferred_zero_bytes"]==n and item["grade"]=="hypothesis"
        assert item["original_sha256_result"] == "not_checked"
        matched = j.plan(*ZERO, "--match-sha256", digest(body))
        j.call("run", matched)
        tree = cli(exe, "query", "--work", j.work, "--job", matched["id"], "--tree", "--unplaced")
        [result] = tree["targets"]
        assert result["original_sha256_result"] == "hypothesis_matched"
        assert result["grade"] == "hypothesis" and result["inferred_zero_bytes"] == n
        stale_evidence(j,p,ref)
        key=ref["summary"]["index_id"]
        for mode in ([],REJECT,[*ZERO,"--max-chain-depth",4]):
            task=j.plan(*mode,"--from-index",key)
            j.call("run",task,fail=True)
            assert not j.output(task).exists()
        replay=j.plan(*ZERO,"--from-index",key)
        j.call("run",replay)
        b=j.report(replay)
        check(b["summary"],b["candidates"],b["receipts"],body,n)
        assert j.files(replay,b)==[body]
        delta=cli(exe,"query","--work",j.work,"--job",replay["id"],"--compare",p["id"])
        for name in ("before","after"):
            t=delta["counts"][name]
            assert t["whole"]==0 and t["inferred_zero_bytes"]==n and t["hypotheses"]==1
        assert delta["counts"]["newly_whole"]==0
        for flags in (["--max-chain-depth",1],["--max-chain-states",1],["--max-chain-edge-checks",1],
                      ["--max-inferred-gap-bytes",n-1],["--max-write",len(body)-1]):
            pl=j.plan(*ZERO,*flags)
            for cmd in ("run","resume"):
                j.call(cmd,pl,fail=True)
                assert j.report(pl)["summary"]["status"]=="budget_exhausted" and not j.report(pl).get("receipts")
        for stage in ("filesystem-batch","writing","published","receipt","index-ready"):
            other=Job(exe,worker,root/stage,spec,opts)
            task=other.plan(*ZERO,"--save-index")
            other.stop(task,stage)
            for _ in range(2):
                other.call("resume",task)
                result=other.report(task)
                compare(result,ref)
                assert other.files(task,result)==[body]
                check(result["summary"],result["candidates"],result["receipts"],body,n)
        assert source.read_bytes()==data
    print("ET07 hypothesis 5 exits, 5 budgets, plan, index and comparison isolation",flush=True)


if __name__=="__main__":
    assert os.environ.get("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
    exe=Path(sys.argv[1]).resolve()
    legacy=Path(sys.argv[2]).resolve() if len(sys.argv)==3 else None
    limits(exe,legacy)
    obscure_footer(exe)
    if worker:=os.environ.get("DRE_RESTART_TEST"):
        isolation(exe,Path(worker).resolve())
    if os.environ.get("DRE_PRIVATE_MOUNT")=="1":
        sparse(exe,legacy)
