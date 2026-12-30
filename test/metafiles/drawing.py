import ctypes as c
import os
from pathlib import Path

assert __debug__ and os.getenv("DRE_REMOTE_LAB")=="1" and os.geteuid()!=0
lib=c.CDLL("libEMF.so.1")
H=c.c_uint
I=c.c_int
def api(name,ret,*parameters):
    f=getattr(lib,name)
    f.restype=ret
    f.argtypes=parameters
    return f

create=api("CreateEnhMetaFileA",H,H,c.c_char_p,c.POINTER(I),c.c_char_p)
close=api("CloseEnhMetaFile",H,H)
release=api("DeleteEnhMetaFile",I,H)
rect=api("Rectangle",I,H,I,I,I,I)
ellipse=api("Ellipse",I,H,I,I,I,I)
move=api("MoveToEx",I,H,I,I,c.c_void_p)
line=api("LineTo",I,H,I,I)
for n in (1,15,1600):
    path=Path("drawing-%d.emf"%n)
    frame=(I*4)(0,0,16000,12000)
    assert not path.exists()
    h=create(0,bytes(path),frame,b"DRE\x00Test Drawing\x00\x00" if n>1 else None)
    for i in range(n):
        rect(h,15+i%120,40,240+i%120,460)
        ellipse(h,15+i%120,40,240+i%120,460)
        move(h,5,5,None)
        line(h,455,370)
    release(close(h))
    assert path.stat().st_size>0
