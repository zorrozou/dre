"""Load inert original bytes for T001–T033. Never execute these strings."""
import json
from pathlib import Path

CASES=Path(__file__).resolve().parents[1]/"internal/validate/plain/testdata/cases.json"


def examples(variant="first"):
    index={"first":0,"second":1}[variant]
    return {k:row[index].encode("utf8") for k,row in sorted(json.loads(CASES.read_text()).items())}


def layout(width,variant,shift=0,short=False):
    data=bytearray()
    positions={}
    for key,p in examples(variant).items():
        start=len(data)
        repeat=1 if short else max(1,min(width-shift,width*3910//4096)//len(p))
        raw=b" "*shift+p*repeat
        assert len(raw)<=width
        padded=raw.ljust(width,b"\0")
        positions[start]=key,padded,len(raw)
        data+=padded+bytes(width)
    return bytes(data),positions
