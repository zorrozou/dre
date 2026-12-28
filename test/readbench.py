"""PF01d. Pair fixed and adaptive readers over the same small members."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from checkpointbench import measure,BODY


def main(exe,old,new):
    for n in (127,2048,8192,20480):
        for r in range(3):
            reports={}
            for name in (["before","after"] if r%2==0 else ["after","before"]):
                with TemporaryDirectory() as d:
                    meter=old if name=="before" else new
                    stats,truth=measure(exe,meter,Path(d)/"job",(BODY+bytes(17))*n,n,n>127)
                    reports[name]=truth
                    print("PF01d sample",n,r,name,*stats,flush=True)
            left,right=reports["before"],reports["after"]
            assert left[1:]==right[1:] and right[0]<left[0]
            print("PF01d equal",n,r,flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or sys.platform!="linux" or os.geteuid()==0:
        raise SystemExit("Use the test lab")
    main(*(Path(s).resolve() for s in sys.argv[1:4]))
