"""Independent PDF originals, revision chains, structure-only bounds and failures."""
from io import BytesIO
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial,packed,baseline

RULES=["pdf"]
ZERO=b"0000000000 65535 f"
BODY=b"% "+b"document"*30+b"\nq\n0.75 g\n0 0 50 50 re\nf\nQ\n"


def table(entries,eol):
    pad=b" " if len(eol)==1 else b""
    return b"".join(entry+pad+eol for entry in entries)


def original(version=b"1.7",eol=b"\n",finish=True,content=BODY):
    parts=[b"<< /Type /Catalog /Pages 2 0 R >>",
           b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
           b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 240 320] /Resources << >> /Contents 4 0 R >>",
           b"<< /Length %d >>"%len(content)+eol+b"stream\n"+content+eol+b"endstream"]
    data=b"%PDF-"+version+eol+b"%\xcc\xed\xfa\xfb"+eol
    rows=[ZERO]
    for i,part in enumerate(parts,1):
        rows.append(b"%010d 00000 n"%len(data))
        data+=b"%d 0 obj"%i+eol+part+eol+b"endobj"+eol
    offset=len(data)
    data+=b"xref"+eol+b"0 5"+eol+table(rows,eol)
    data+=b"trailer"+eol+b"<< /Root 1 0 R /Size 5 >>"+eol+b"startxref"+eol
    return data+str(offset).encode()+eol+b"%%EOF"+(eol if finish else b"")


def reference(body):
    return int(body.rsplit(b"startxref",1)[-1].split()[0])


def append(body,i):
    previous=reference(body)
    p=len(body)
    item=b"5 0 obj\n<< /Subject (revision %d with \\(parentheses\\) /Prev 7) >>\nendobj\n"%i
    xref=p+len(item)
    return (body+item+b"xref\n5 1\n"+table([b"%010d 00000 n"%p],b"\n")
            +b"trailer\n<< /Info 5 0 R /Prev %d /Size 6 /Root 1 0 R >>\nstartxref\n%d\n"%(previous,xref)+b"%%EOF\n")


def oracle(body,warning=None):
    from pypdf import PdfReader
    with TemporaryDirectory() as tmp:
        path=Path(tmp)/"document.pdf"
        path.write_bytes(body)
        path.chmod(0o400)
        p=subprocess.run(["qpdf","--check",path],capture_output=True,timeout=15)
        if warning is None:
            assert p.returncode==0,p.stderr[:300]
        else:
            lines=p.stderr.splitlines()
            assert p.returncode==3 and len(lines)==2 and lines[0].startswith(b"WARNING: ") and warning in lines[0],p.stderr
            assert lines[-1]==b"qpdf: operation succeeded with warnings"
        assert path.read_bytes()==body
    reader=PdfReader(BytesIO(body),strict=True)
    assert len(reader.pages)>=1
    for page in reader.pages:
        stream=page.get_contents()
        if stream is not None:
            stream.get_data()


def from_tools():
    from pypdf import PdfWriter
    writer=PdfWriter()
    for i in range(13):
        writer.add_blank_page(width=200+i,height=301)
    writer.add_metadata({"/Title":"备份文件说明"})
    buf=BytesIO()
    writer.write(buf)
    src={"pypdf":buf.getvalue()}
    with TemporaryDirectory() as d:
        path=Path(d)/"input.pdf"
        path.write_bytes(buf.getvalue())
        for name,args in [
            ("plain",["--object-streams=disable"]),
            ("streams",["--object-streams=generate"]),
            ("no-filter",["--object-streams=generate","--stream-data=uncompress"]),
            ("linear",["--linearize"]),
            ("linear-stream",["--linearize","--object-streams=generate"]),
            ("linear-plain",["--linearize","--object-streams=generate","--stream-data=uncompress"]),
        ]:
            result=subprocess.check_output(["qpdf","--static-id",*args,path,"-"],timeout=15)
            src[name]=result
        assert b"/Predictor 12" in src["streams"] and b"/Type /XRef" in src["no-filter"]
        assert src["linear"].count(b"%%EOF")==2
    return src


def docs(extra):
    source={
        "pdf-10":original(b"1.0"),
        "pdf-14":original(b"1.4",b"\r\n"),
        "pdf-15":original(b"1.5",b"\r"),
        "pdf-17":original(),
        "pdf-20":original(b"2.0"),
        "no-eol":original(b"1.6",finish=False),
        "false-tail":original(content=b"% startxref\n% ignoring\n%%EOF\n"+BODY),
        "false-pointer":original(content=b"BT\n(test\nstartxref\n23\n%%EOF\n) Tj\nET\n"+BODY),
        "long":original(b"1.3",content=BODY*521),
    }
    if extra:
        source.update(from_tools())
        for name,data in source.items():
            try:
                oracle(data)
            except Exception as e:
                raise AssertionError(name) from e
    assert len(set(map(digest,source.values())))==len(source)
    return source


def exact(exe,src):
    image,pos=packed(src)
    for w in (23,4096,1<<20):
        s,c,r=trial(exe,image,RULES,"--window",w)
        actual={entry["candidate_id"]:entry["sha256"] for entry in r}
        assert len(c)==len(r)==len(src),[(pos[x["region"]["offset"]],x["grade"],x["evidence"][1]) for x in c if x["id"] not in actual]
        for x in c:
            name=pos[x["region"]["offset"]]
            assert x["version"]=="revision-1" and x["grade"]=="structured" and x["driver"]=="pdf"
            assert x["region"]["length"]==len(src[name]) and actual[x["id"]]==digest(src[name]),name
        assert s["written"]==sum(map(len,src.values()))
    assert not trial(exe,image,[])[2]
    b=src["pdf-14"]
    for w in (1,2,5):
        _,c,r=trial(exe,b"!"+b+b,RULES,"--window",w)
        assert len(c)==len(r)==2 and all(x["sha256"]==digest(b) for x in r)
    for delta in (2,b.rindex(b"%%EOF")+2):
        _,c,r=trial(exe,bytes((4<<20)-delta)+b+bytes(30),RULES)
        assert len(c)==len(r)==1 and r[0]["sha256"]==digest(b)
    print("PDF01",len(src),"originals",s["written"],"bytes, 3 windows, both marker seams")


def chain(exe,versions):
    last=versions[-1]
    for args,expected in [([],versions),(["--outer-only"],[last]),(["--outer-only","--match-sha256",digest(versions[1])],[versions[1]])]:
        s,c,r=trial(exe,last,RULES,*args)
        assert [x["version"] for x in c]==[f"revision-{i+1}" for i in range(len(versions))],c
        assert [x["region"]["length"] for x in c]==list(map(len,versions))
        assert sorted(x["sha256"] for x in r)==sorted(map(digest,expected))
    prev=str(reference(versions[-2])).encode()
    at=last.rindex(b"/Prev ")+6
    assert last[at:at+len(prev)]==prev
    broken=last[:at]+b"9"*len(prev)+last[at+len(prev):]
    for raw in (broken,last[:-5],last[:reference(last)+9]):
        s,c,r=trial(exe,raw,RULES)
        assert [x["sha256"] for x in r]==list(map(digest,versions[:-1]))
    print("PDF01 revisions",len(versions),"lengths",list(map(len,versions)),"chain, invalid Prev, truncation, individual selection")


def revisions(exe,src):
    a=[src["pdf-17"]]
    for i in (2,3,4):
        a.append(append(a[-1],i))
    chain(exe,a)
    if "pypdf" in src:
        from pypdf import PdfWriter
        for b in a:oracle(b)
        a=[src["pypdf"]]
        for i in (2,3):
            writer=PdfWriter(BytesIO(a[-1]),incremental=True)
            writer.add_metadata({"/Subject":f"revision {i}"})
            out=BytesIO()
            writer.write(out)
            assert out.getvalue().startswith(a[-1])
            a.append(out.getvalue())
            warning=(b"xref entry for the xref stream itself is missing" if i==2 else
                     b"reported number of objects (19) is not one plus the highest object number (16)")
            oracle(a[-1],warning)
        _,hits,_=trial(exe,a[-1],RULES)
        assert all("missing self-entry" in x["evidence"][1]["reason"] for x in hits[1:])
        chain(exe,a)


def damage(exe,src):
    b=src["pdf-17"]
    def replace(key,value):
        assert key in b and len(key)==len(value)
        return b.replace(key,value,1)
    broken=[replace(b"1 0 obj",b"9 0 obj"),replace(b"0000000015",b"0000000014"),
            replace(b"/Root 1",b"/Root 8"),replace(b"/Size 5",b"/Size 3"),replace(b"xref\n0",b"xref\n1"),
            replace(b"startxref",b"startxree"),b[:-2],b[:reference(b)]+b"\n%%EOF\n",
            b.replace(b" /Size 5 ",b" /Size 5 /Size 5 "),b.replace(b" /Size 5 ",b" /Size 5 /Prev 9 "),
            b.replace(b" /Size 5 ",b" /Size 5 /XRefStm 1 "),b.replace(b" /Size 5 ",b" /Label ( /Size 5 ) "),
            b.replace(b" /Root 1 0 R ",b" /Nested << /Root 1 0 R >> ")]
    for i,image in enumerate(broken):
        assert not trial(exe,image,RULES,"--allow-partial")[2],i
    for opts in [["--max-record",len(b)-2],["--read",f"1:{len(b)-1}"],["--gap",f"{reference(b)}:7"],
                 ["--gap","16:2"],["--directory","dir"],["--match-sha256",digest(b+b)]]:
        assert not trial(exe,b,RULES,*opts)[2],opts
    cut=b.index(BODY)+101
    for allow in [[],["--allow-partial"]]:
        s,c,r=trial(exe,b,RULES,"--gap",f"{cut}:13",*allow)
        assert c[0]["grade"]=="partial" and len(r)==(2 if allow else 0)
        if allow:
            assert [x["sha256"] for x in r]==[digest(b[:cut]),digest(b[cut+13:])]
    changed=b[:cut]+b"#"+b[cut+1:]
    assert trial(exe,changed,RULES)[1][0]["grade"]=="structured"
    assert not trial(exe,changed,RULES,"--match-sha256",digest(b))[2]
    if "streams" in src:
        stream=src["streams"]
        assert not trial(exe,stream,RULES,"--max-expanded",1)[2]
        p=stream.index(b"stream\n",reference(stream))+7
        assert not trial(exe,stream[:p]+b"\0"+stream[p+1:],RULES)[2]
        linear=src["linear"]
        i=linear.index(b"/L ")+3
        assert not trial(exe,linear[:i]+b"9"+linear[i+1:],RULES)[2]
    print("PDF01 broken tables, wrong offsets, gaps, digest restriction and no guessed endings")


def suffixes(root,src):
    # An omitted line ending is an exact-match miss, and often harmless
    # for readers. Report this metric separately from truncating a page.
    for label in ("sector","shift"):
        combined=set()
        where=Path(root)/label
        for inv in sorted(where.glob("old-*/inventory.json")):
            status=json.loads(inv.read_text())
            expected={k:digest(v.rstrip(b"\r\n")) for k,v in src.items()}
            normalized=set(status["confirmed"])
            for item in status["items"]:
                if item.get("role")=="payload":
                    normalized.update(k for k,h in expected.items() if item.get("digest")==h)
            combined.update(normalized)
        print("PDF01",label,"legacy union allowing terminal EOL only",len(combined),sorted(set(src)-combined))


if __name__=="__main__":
    assert os.getenv("DRE_REMOTE_LAB")=="1" and len(sys.argv) in (2,4)
    exe=sys.argv[1]
    src=docs(os.environ.get("DRE_PDF")=="1")
    exact(exe,src)
    revisions(exe,src)
    damage(exe,src)
    if len(sys.argv)==4:
        baseline(exe,src,*sys.argv[2:],RULES,"PDF01")
        suffixes(sys.argv[3],src)
