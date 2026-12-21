"""Compare the public support boundary to the compiled registry, without images."""
import json
import os
import re
from pathlib import Path
import subprocess
import sys


def profiles(binary, *args):
    return json.loads(subprocess.check_output([binary, "capabilities", *args], timeout=10))


def table(text):
    documented = {}
    for line in text.splitlines():
        if not line.startswith("| `"):
            continue
        row = [item.strip() for item in line.strip("|").split("|")]
        if len(row) != 5 or row[2] not in ("carver", "filesystem"):
            continue
        name, version = (item.strip("`") for item in row[:2])
        tags = row[3].split() if row[3] != "—" else []
        assert name not in documented and len(tags) == len(set(tags))
        assert "](" in row[4], (name, "missing verification")
        documented[name] = (version, row[2], sorted(tags))
    return documented


def review_matrix(root, docs, methods, info):
    """Treat planned inputs as assessment items, never runtime features."""
    def rows(text):
        for line in text.splitlines():
            if line.startswith("| "):
                yield [s.strip() for s in line.strip("|").split("|")]

    def between(text,start,end):
        return text.split("## "+start+"\n",1)[1].split("## "+end+"\n",1)[0]

    matrix = {}
    levels = ("样本","驱动可接","补共用层","需输入")
    for cells in rows(between(docs,"兼容性矩阵","与块设备层的边界")):
        if not cells[0].startswith("["):
            continue
        assert len(cells)==4 and all(cells) and "](https://" in cells[0],cells
        name = cells[0][1:].split("](",1)[0]
        state,why = cells[3].split(" · ",1)
        assert name and name not in matrix and state in levels and why,cells
        matrix[name] = state
    assert len(matrix)>=55
    totals = {x:sum(one==x for one in matrix.values()) for x in levels}
    head = methods.split("## 先确定接入位置",1)[0]
    assert totals=={k:int(n) for k,n,_ in rows(head) if k in levels}
    assert str(len(matrix))+" 项" in head
    ext = (root/"scripts"/"verify-driver.sh").read_text()
    integ = (root/"scripts"/"verify-filesystems.sh").read_text()
    exposed = set()
    for cells in rows(between(methods,"公共入口","逐项对应")):
        if not cells[0].startswith("`"):
            continue
        assert len(cells)==4 and all(cells),cells
        label = cells[0].strip("`")
        assert label not in exposed and "](../pkg/" in cells[1]
        proof = cells[-1].split("](../",1)[1].removesuffix(")")
        assert (root/proof).is_file() and proof in (ext if proof.startswith("examples/") else integ),proof
        exposed.add(label)
    assert len(exposed)>=25
    declared = {row["name"] for row in info if row["kind"]=="filesystem"}
    backed,used,seen = set(),set(),set()
    for cells in rows(between(methods,"逐项对应","如何维护")):
        if cells[0] in ("输入","---"):
            continue
        assert len(cells)==4 and all(cells),cells
        name,methods_text,_,proof = cells
        assert name in matrix and name not in seen,name
        seen.add(name)
        labels = [x.strip("`") for x in methods_text.split()]
        assert len(set(labels))==len(labels)>0 and set(labels)<=exposed,(name,labels)
        used.update(labels)
        if matrix[name]!="样本":
            assert proof=="—",name
            continue
        match = re.fullmatch(r"\[`([a-z0-9_-]+)`\]\(\.\./(test/[a-z0-9_-]+\.py)\)",proof)
        assert match is not None,proof
        driver,fixture = match.groups()
        assert driver in declared and fixture in integ and (root/fixture).is_file(),proof
        backed.add(driver)
    assert seen==matrix.keys(),set(matrix)-seen
    assert backed==declared,(backed,declared)
    assert exposed==used,exposed-used
    return len(matrix),len(used),totals,len(backed)


def main(binary):
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Run on the designated lab with assertions enabled")
    brief = profiles(binary)
    details = profiles(binary, "--details")
    info = details.pop("profiles")
    assert brief == details and [s["name"] for s in info] == brief["drivers"]
    docs = (Path(__file__).resolve().parents[1] / "docs" / "FILESYSTEMS.md").read_text()
    truth = table(docs)
    assert set(truth) == set(brief["drivers"]), (truth.keys(), brief["drivers"])
    for record in info:
        flags = [key for key in ("multi_device", "locate", "allocation", "allocation_history") if record[key]]
        if record["kind"] == "filesystem":
            features = record["features"]
            flags.extend(features.get("codecs", []))
            flags.extend(record.get("methods", []))
            flags.extend(k for k, v in features.items() if v is True)
        actual = (record["version"], record["kind"], sorted(flags))
        assert actual == truth[record["name"]], (record, truth[record["name"]])
    root = Path(__file__).resolve().parents[1]
    methods = (root/"docs"/"FS_METHODS.md").read_text()
    count,apis,totals,drivers = review_matrix(root,docs,methods,info)
    print("Driver declarations checked",len(info),"profiles and",count,"input families",apis,
          "public entry points",drivers,"sampled drivers",totals)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())
