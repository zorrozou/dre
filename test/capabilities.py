"""Compare the public support boundary to the compiled registry, without images."""
import json
import os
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
    matrix = docs.split("## 兼容性矩阵\n")[1].split("## 与块设备层的边界\n")[0]
    rows = [line for line in matrix.splitlines() if line.startswith("| [")]
    for line in rows:
        cells = [s.strip() for s in line.strip("|").split("|")]
        assert len(cells) == 4 and all(cells), line
        assert "(https://" in cells[0], line
        assert cells[-1].split(" · ")[0] in {"样本", "补共用层", "驱动可接", "需输入"}, line
    assert len(rows) >= 33
    print("Driver declarations checked", len(info), "profiles and", len(rows), "input families")


if __name__ == "__main__":
    main(Path(sys.argv[1]).resolve())
