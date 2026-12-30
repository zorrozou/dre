"""XF07r. Two cleared inodes depending on the same directory record."""
from pathlib import Path
import sys

from xfsaliases import PAYLOADS, check_report, references
from xfsblockaliases import dependencies
from xfsdevices import create, require_lab, retained_case, spec, trial
from xfsheldaliases import conflicts


def shared(exe, root, block):
    doc, ids = spec(root, None), references(root)
    report, data = trial(exe, root, doc, "--include-live")
    full = check_report(report, data, ids, PAYLOADS, padded=True)
    assert dependencies(root/"image", ids, full) == {"replace", "raw"}
    assert conflicts(exe, root, doc, ids, full, block) == 1
    print("XF07r shared", block, 8, 2, len(data), sum(map(len, data)), flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    for mode, block in (("xaliasblocklast1k", 1024), ("xaliasblocklast", 4096)):
        with retained_case(mode) as root:
            create(root, mode)
            shared(exe, root, block)
