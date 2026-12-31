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
    assert len(matrix)>=75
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
    assert len(exposed)>=58
    declared = {row["name"] for row in info if row["kind"]=="filesystem"}
    locators = {row["name"] for row in info if row["kind"]=="filesystem" and row["locate"]}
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
        for key in ("LocatingDriver", "CheckLocator"):
            assert (key in labels) == (driver in locators), (driver, key, labels)
        backed.add(driver)
    assert seen==matrix.keys(),set(matrix)-seen
    assert backed==declared,(backed,declared)
    assert exposed==used,exposed-used
    # Check the driver guide and the adjacent source layers separately.
    # A virtual disk, a volume and its filesystem can refer to one image.
    examples = set(re.findall(r"examples/([a-z0-9_-]+)/",ext))
    dirs = {x.name for x in (root/"examples").iterdir() if x.is_dir() and list(x.glob("*.go"))}
    assert examples==dirs and len(examples)>=42,(examples^dirs)
    summary = (root/"README.md").read_text()
    summary_line = next(x for x in summary.splitlines() if "(docs/FS_METHODS.md)" in x)
    for number,unit in ((len(matrix),"项输入"),(len(exposed),"个公开入口"),(len(examples),"个仓库外示例")):
        assert f"{number} {unit}" in summary_line,summary_line
    assert f"{len(matrix)} 项输入" in docs
    src = (root/"docs"/"SOURCES.md").read_text()
    features,proofs = set(),set()
    for cells in rows(between(src,"卷、容器与采集方式","先验证什么")):
        if cells[0] in ("来源","---"):
            continue
        assert len(cells)==5 and all(cells),cells
        label,reference,apis,_,proof = cells
        assert label not in features and "](" in reference
        features.add(label)
        keys=[x.strip("`") for x in apis.split()]
        assert keys and len(set(keys))==len(keys) and set(keys)<=exposed,cells
        if proof=="待接入":
            continue
        evidence=re.fullmatch(r"\[局部实测\]\(\.\./(test/[a-z0-9_-]+\.py)\)",proof)
        assert evidence and evidence[1] in integ and (root/evidence[1]).is_file(),proof
        proofs.add(evidence[1])
    assert len(features)>=25 and len(proofs)>=10
    assert f"{len(features)} 项" in src.split("## 先验证什么")[0]
    print("Source layers checked",len(features),"entries",len(proofs),"distinct test files",len(examples),"external examples")
    return len(matrix),len(used),totals,len(backed)


def check_recovery_table(root, info):
    from fsquality_cases import CASES
    systems = {x["name"]: x["version"] for x in info if x["kind"] == "filesystem"}
    assert systems and CASES.keys() == systems.keys(), ("FS05 cases", systems.keys() ^ CASES.keys())
    recorded, totals = {}, []
    document = root/"docs"/"verification"/"FS05.md"
    for line in document.read_text().splitlines():
        if not line.startswith(("| `", "| 合计 |")):
            continue
        cells = [item.strip() for item in line.strip("|").split("|")]
        assert len(cells) == 9
        counts = [int(n) for n in cells[4:]]
        if cells[0] == "合计":
            assert not totals
            totals = counts
            continue
        name = cells[0].strip("`")
        assert name not in recorded and min(counts) >= 0 and counts[1] > 0
        for cell, prefix in zip(cells[2:4], ("internal/fs/", "test/"), strict=True):
            link, = re.findall(r"\]\(([^)]+)\)", cell)
            target = (document.parent/link).resolve()
            assert target.is_relative_to(root/prefix) and target.is_file(), link
        recorded[name] = (cells[1], counts)
    actual = {name: version for name, (version, _) in recorded.items()}
    assert actual == systems, ("FS05 verification versions", actual, systems)
    assert totals == list(map(sum, zip(*(v[1] for v in recorded.values()), strict=True)))
    return {name: tuple(counts) for name, (_, counts) in recorded.items()}


def main(binary):
    if not __debug__ or os.getenv("DRE_REMOTE_LAB") != "1":
        raise SystemExit("Run on the designated lab with assertions enabled")
    brief = profiles(binary)
    details = profiles(binary, "--details")
    info = details.pop("profiles")
    check_recovery_table(Path(__file__).resolve().parents[1], info)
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
        if record.get("inode_inspection"):
            assert record["kind"]=="filesystem" and record["inode_inspection"]
            flags.append("inode_inspection")
        if record.get("inode_details"):
            assert record["kind"]=="filesystem" and record["inode_inspection"]
            flags.append("inode_details")
        if record.get("inode_map"):
            assert record["kind"]=="filesystem" and record["inode_inspection"]
            flags.append("inode_map")
        if record.get("live_directories"):
            assert record.get("directory_inspection")
            flags.append("live_directories")
        if record.get("live_directory_methods"):
            assert set(record["live_directory_methods"])<=set(record["methods"])
            flags.append("live_directory_methods")
        assert bool(record.get("live_directories"))==(record["name"]=="ext4")
        assert record.get("live_directory_methods",[])==(["v4-owners","v4-released-names"] if record["name"]=="xfs" else [])
        assert bool(record.get("directory_file_history"))==(record["name"]=="ext4")
        if record.get("directory_file_history"):
            assert record.get("directory_history")
            flags.append("directory_file_history")
        if record.get("directory_history"):
            assert record.get("directory_inspection")
            flags.append("directory_history")
        if record.get("directory_inspection"):
            flags.append("directory_inspection")
        if record.get("probe_backups"):
            flags.append("backup_probe")
        if record["name"]=="ext4":
            assert record["probe_block_formats"]==["gzip","lucene","zip"]
        else:
            assert "probe_block_formats" not in record
        if record.get("probe_block_sizes"):
            assert record["probe_block_sizes"]==sorted(set(record["probe_block_sizes"]))
            flags.append("block_probe")
        actual = (record["version"], record["kind"], sorted(flags))
        assert actual == truth[record["name"]], (record, truth[record["name"]])
    root = Path(__file__).resolve().parents[1]
    methods = (root/"docs"/"FS_METHODS.md").read_text()
    count,apis,totals,drivers = review_matrix(root,docs,methods,info)
    print("Driver declarations checked",len(info),"profiles and",count,"input families",apis,
          "public entry points",drivers,"sampled drivers",totals)


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())
