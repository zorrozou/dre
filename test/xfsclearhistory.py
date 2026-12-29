"""XF07g. Extra empty XFS commits before slot retirement."""
import argparse
from pathlib import Path
import re

from xfsaliases import PAYLOADS,check_report,references,saved,scope
from xfsdevices import create,require_lab,retained_case,spec,trial
from xfsfinalnames import conflicts,upgrade


def check(exe,previous,root,mode):
    create(root,mode)
    ids=references(root)
    doc=spec(root,None)
    padded="block" in mode
    unit=1024 if mode.endswith("1k") else 4096
    if previous:
        before,bodies=trial(previous,root,doc,"--include-live")
        check_report(before,bodies,ids,("active","new","raw"),padded=padded)
        print("XF07g prior",mode,len(bodies),sum(map(len,bodies)),flush=True)
        if mode=="xaliasrepeat1k":upgrade(exe,previous,root,doc,ids,old="30",tag="XF07g")
    report,bodies=trial(exe,root,doc,"--include-live")
    found=check_report(report,bodies,ids,PAYLOADS,padded=padded)
    extra=0
    for key,reason in (("old","two hard links"),("replace","verified live file")):
        note,=[x for x in found[key]["evidence"] if x["check"]=="XFS linked versions"]
        assert note["result"]=="corroborated" and reason in note["reason"]
        why=note["reason"]
        if "repeat" in mode:assert "empty inode" in why
        cleared=int(re.search(r"cleared at ([0-9a-f]{16})",why)[1],16)
        again=[int(x,16) for x in re.findall(r"empty unlinked fork again at ([0-9a-f]{16})",why)]
        assert (1 if "repeat" in mode else 2)<=len(again)<=3
        assert cleared<again[0] and again==sorted(set(again))
        extra+=len(again)
    print("XF07g complete",mode,len(bodies),sum(map(len,bodies)),extra,flush=True)
    if mode in ("xaliasrepeat1k","xaliasblockagainlast"):
        conflicts(exe,root,doc,ids,found,padded,unit,tag="XF07g")
        scope(exe,root,doc,ids,tag="XF07g",block=unit,padded=padded)
        saved(exe,root,doc,ids,tag="XF07g",padded=padded)


if __name__=="__main__":
    require_lab()
    parser=argparse.ArgumentParser()
    parser.add_argument("exe",type=Path)
    parser.add_argument("--previous",type=Path)
    args=parser.parse_args()
    for prefix in ("xaliasblock","xalias"):
        for phase in ("repeat","againlast"):
            for suffix in ("1k","","4k"):
                mode=prefix+phase+suffix
                with retained_case(mode) as root:
                    check(args.exe.resolve(strict=True),args.previous,root,mode)
