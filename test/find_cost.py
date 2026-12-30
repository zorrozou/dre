"""BM03. Locate known file properties in an offline index, then verify the selected bytes."""
from hashlib import shake_256
import json
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from ext4 import tool
from preview import Pair
from queryreports import output
from querytokens import offline
from restart import snapshot
from xfsdevices import require_lab

LIMITS = ("--driver","ext4","--include-live")
FILTER = ("--directory","reports","--contains","ledger","--suffix",".csv","--ignore-case",
          "--min-size","256","--max-size","258","--status","live","--stream=")


def image(root, n, wanted):
    # Put matches on opposite ends. Near misses include all the name
    # predicates but a wrong size, a wrong suffix, and a peer directory.
    indexes = {n-1} | set(range(wanted-1))
    disk = root/"image"
    with disk.open("xb") as f:
        f.truncate(32 << 20)
    tool("mkfs.ext4","-q","-F","-b","4096",disk)
    lines = ["mkdir /reports","mkdir /reports2"]
    files, hits = {}, {}
    for i in range(n+1):
        length = 256+i%3
        name = f"Ledger-{i:06d}.CSV"
        directory = "reports" if i < n else "reports2"
        if i < n and i not in indexes:
            if i%3 == 0:
                length = 259
            elif i%3 == 1:
                name += ".old"
            else:
                name = f"summary-{i:06d}.csv"
        path = directory+"/"+name
        data = shake_256(path.encode()).digest(length)
        source = root/("original-"+str(i))
        source.write_bytes(data)
        lines.append(f"write {source} /{path}")
        files[path] = data
        if i in indexes:
            hits[path] = data
    tool("debugfs","-w","-f","-",disk,data=("\n".join(lines)+"\n").encode())
    assert len(hits) == wanted and len(files) == n+1
    return disk.read_bytes(), files, hits


def locate(exe, root, n, wanted, count, trial):
    raw, files, hits = image(root, n, wanted)
    job = Pair(exe, root, raw)
    p = job.plan(*LIMITS,"--save-index","--list-only")
    r = job.run(p)
    key = r["summary"]["index_id"]
    expected = {}
    for x in r["candidates"]:
        if x["file"]["status"] != "live":
            continue
        link, = x["file"]["links"]
        name = link["path"]
        assert name in files and link["proven"] and x["file"]["size"] == len(files[name])
        assert name not in expected
        expected[name] = [name,x["id"],len(files[name])]
    assert set(expected) == set(files)
    answer = sorted(expected[name] for name in hits)

    def ask(what, *args):
        return output(exe, what, *job.ref(p), *args)

    def versions(opts, limit, brief=False):
        pages, found, used = [], [], [p["id"]]
        pos = 0
        while True:
            response = output(exe,"versions","--work",job.work,"--job",used[-1],*opts,*(("--brief",) if brief else ()),
                              "--limit",limit,"--offset",pos)
            page = json.loads(response)
            pages.append(response)
            seal = page["sources"][0]["snapshot"]
            if pos == 0:
                used.append(p["id"]+"@"+seal)
            assert used[-1] == p["id"]+"@"+seal and page["whole"] == 0
            assert ("items" not in page) == brief and ("hits" in page) == brief
            for item in page["hits" if brief else "items"]:
                if brief:
                    assert item["source"] == 0 and page["sources"][0]["job_id"] == p["id"]
                    assert not set(item).intersection(("file","sha256","job_id","key"))
                path, = item["paths"]
                assert item["status"] == "live" and item["delivery"]["grade"] == "listed"
                found.append([path,item["candidate_id"],item["size"]])
            if not page.get("next"):
                break
            pos = page["next"]
            assert pos == len(found) < page["rows"]
        return pages, found

    result, found = versions(FILTER, 64)
    assert sorted(found) == answer
    # The same names and IDs must actually recover the intended bytes.
    delivery = job.plan(*LIMITS,"--from-index",key,"--directory","reports",
                        *(s for _,cid,_ in found for s in ("--candidate",cid)))
    done = job.run(delivery)
    assert done["summary"]["reused_index"] == key
    received = {}
    for item in done["receipts"]:
        data = (job.target/("job-"+delivery["id"])/item["file"]).read_bytes()
        assert item["verified"] and item["sha256"] == digest(data) and item["candidate_id"] not in received
        received[item["candidate_id"]] = data
    assert received == {cid:hits[name] for name,cid,_ in answer}
    preserved = snapshot(job.work)
    job.src.rename(root/"absent")
    job.target.rename(root/"archived")
    # Compare actual offline response text, including pagination overhead.
    result2, found2 = versions(FILTER, 64)
    assert result == result2 and found == found2
    brief, short = versions(FILTER, 64, True)
    assert len(result) == len(brief) and short == found
    for original, compact in zip(result, brief, strict=True):
        left, right = json.loads(original), json.loads(compact)
        items, rows = left.pop("items"), right.pop("hits")
        assert left == right
        for row, item in zip(rows, items, strict=True):
            assert item.pop("job_id") == p["id"] and not item.pop("key").get("stream")
            assert row == dict(item, source=0)
    tree, full = [], {}
    while True:
        page = ask("query","--tree","--directory","reports","--offset",len(full),"--limit",256)
        tree.append(page)
        view = json.loads(page)
        for entry in view["entries"]:
            assert entry["kind"] == "file"
            row = view["targets"][entry["target_index"]]
            name = "reports/"+entry["name"]
            assert name not in full
            full[name] = [name,row["candidate_id"],row["size"]]
        if not view.get("next"):
            break
        assert view["next"] == len(full) < n
    assert full == {name:v for name,v in expected.items() if name.startswith("reports/")}
    filtered = [row for name,row in full.items() if "ledger" in name.lower() and
                name.lower().endswith(".csv") and 256 <= row[2] <= 258]
    assert sorted(filtered) == answer
    exact, known = [], []
    for i in range(0,wanted,16):
        paths = [arg for name,_,_ in answer[i:i+16] for arg in ("--path",name)]
        pages, items = versions(paths,64)
        exact.extend(pages)
        known.extend(items)
    assert sorted(known) == answer
    ordinary = ask("query")
    assert json.loads(ordinary) == r and snapshot(job.work) == preserved
    projection = json.dumps(answer,separators=(",",":"),ensure_ascii=False).encode()
    if count:
        def tokens(pages):
            return sum(count(b) for b in pages)
        print("find-cost",trial,n,wanted,len(tree),len(result),len(exact),
              count(ordinary),tokens(tree),tokens(exact),tokens(result),tokens(brief),count(projection),flush=True)
    else:
        print("RU03k",n,wanted,len(tree),len(result),len(exact),sum(map(len,received.values())),flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    count = None
    if sys.argv[2:]:
        assert sys.argv[2:] == ["--tokens"] and os.environ.get("TIKTOKEN_CACHE_DIR")
        import tiktoken
        import tiktoken.load
        tiktoken.load.read_file = offline
        assert tiktoken.__version__ == "0.12.0"
        enc = tiktoken.get_encoding("o200k_base")
        count = lambda b: len(enc.encode_ordinary(b.decode()))
    for trial in range(1,4 if count else 2):
        for n, wanted in ((1,1),(16,3),(96,3),(512,3),(130,65)):
            with TemporaryDirectory() as temp:
                locate(exe,Path(temp),n,wanted,count,trial)
