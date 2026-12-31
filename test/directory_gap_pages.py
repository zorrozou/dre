"""RU04o. Compare all gap pages with a manifest recorded before deletion."""
from collections import Counter
from pathlib import Path
import sys

from acceptance import cli
from directory import identity, make
from directory_coverage import COUNT, EXT, HISTORY, NARROW, TREE
from directory_gaps import group_args
from directory_hints import job, output, pages, state
from directory_snapshot import PIN
from xfsdevices import require_lab

TAG = "RU04o"


def verify(exe, old, size):
    data, truth = make(size, "gaps")
    removed = {id: parent for id, parent, name in truth if name == b"removed"}
    files = {(id, parent, name) for id, parent, name in truth if name.startswith(b"draft-")}
    labels = {id: name for id, parent, name in truth if name.startswith(b"case-")}
    assert len(files) == 145 and len(removed) == len(labels) == 73
    for history in (False, True):
        options = (*EXT, HISTORY) if history else EXT
        with job(old or exe, data, *options) as ref:
            before = state(ref)
            query = ("query", *ref)
            d = cli(exe, *query)["directories"]
            target = files | ({(key, parent, b"removed") for key, parent in removed.items()} if history else set())
            assert identity(d) == target and len(d["entries"]) == len(target)
            cmd = (*query, COUNT)
            info = cli(exe, *cmd)
            seal = (PIN, info["snapshot"])
            assert info["observed_names"] == len(target) and info["gap_groups"] == 73
            assert info["matched_rows"] == 293 and info["report_status"] == "completed"
            expected = Counter(removed[parent] if history else parent for _, parent, _ in files)
            if history:
                expected.update(removed.values())
            want = sorted(expected.items(), key=lambda pair: (-pair[1], pair[0]))
            for cap in (7, 32):
                groups = []
                while len(groups)<len(want):
                    args = (*cmd, "--limit", cap)
                    if groups:
                        args += (*seal, "--offset", len(groups))
                    raw = output(exe, *args)
                    if old and not groups:
                        assert raw == output(old, *args)
                    page = cli(exe, *cmd, "--limit", cap, *seal, "--offset", len(groups))
                    assert raw == output(exe, *cmd, "--limit", cap, *seal, "--offset", len(groups))
                    batch = page.pop("gaps")
                    assert page == info and len(batch)==min(cap, len(want)-len(groups))
                    groups.extend(batch)
                assert [(g["object"],g["names"]) for g in groups] == want
                assert all(g["target"]=="deleted" and g["reason"]=="missing-name" and g["names"]==g["observations"] for g in groups)
                for index in (len(want), 2**31-1):
                    assert cli(exe, *cmd, "--limit", cap, *seal, "--offset", index)==info
            g = groups[-1]
            _, rows, _ = pages(exe, ref, *seal, *group_args(g))
            refs = {i for row in rows for i in row["entry_refs"]}
            assert len(rows)==g["names"] and g["example_ref"] in refs
            assert {d["pages"][d["entries"][i]["page"]]["owner"] for i in refs} == ({g["object"]} | {k for k,v in removed.items() if v==g["object"]} if history else {g["object"]})
            subset = cli(exe, *cmd, *seal, "--hint-kind","file","--offset",72,"--limit",32)
            assert subset["gap_groups"]==73 and subset["observed_names"]==145 and len(subset["gaps"])==1
            if size==1024 and not history:
                bad = [("--offset",0),("--offset",1,"--limit",8),("--offset",1,*seal),
                       ("--offset",-1,*seal,"--limit",2),("--offset",1,*seal,"--limit",0),
                       ("--offset",1,*seal,"--limit",33),("--offset",1,PIN,"0"*64,"--limit",1)]
                for extra in bad:
                    output(exe, *cmd, *extra, fail=True)
                print(TAG,"negative",len(bad),flush=True)
            assert state(ref)==before
            print(TAG, size, int(history), len(target), len(groups), g["names"],flush=True)
    with job(exe, data, *EXT, HISTORY, NARROW) as ref:
        info = cli(exe, "query", *ref, COUNT, "--limit",32)
        assert info["gap_groups"] == 0 and info["observed_names"] == 292 and "gaps" not in info
        seal = (PIN, info["snapshot"])
        _, rows, _ = pages(exe,ref,*seal,"--hint-kind","file","--hint-chain","rooted")
        expected = {id: (labels[removed[parent]]+b"/removed/"+name).decode() for id, parent, name in files}
        assert len(rows)==145 and {x["object"]: x["display_path"] for x in rows}==expected
        print(TAG,"rooted",size,len(rows),flush=True)


if __name__=="__main__":
    require_lab()
    exe=Path(sys.argv[1]).resolve(strict=True)
    old=Path(sys.argv[2]).resolve(strict=True) if len(sys.argv)>2 else None
    for width in (1024,2048,4096):
        verify(exe,old,width)
