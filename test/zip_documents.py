"""FC03i. Recover compressed XML and class records without a central directory."""
import base64
from io import BytesIO
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
from xml.etree import ElementTree as ET
from zipfile import ZipFile

from acceptance import digest
from binary import trial
from preview import Pair
from receiptcheck import verify_all
from restart import snapshot
from xfsdevices import require_lab
from zip_entry import ARGS,outcomes
from zip_content import read
from ziparchives import archive


def parts():
    # Small, synthetic XML packages with two independent answers. No
    # claim that an office suite can open the surviving fragments.
    roots = "http://schemas.openxmlformats.org/"
    office = roots+"officeDocument/2006/relationships"
    rel = roots+"package/2006/relationships"
    types = roots+"package/2006/content-types"
    word = roots+"wordprocessingml/2006/main"
    excel = roots+"spreadsheetml/2006/main"
    def xml(raw):
        b = raw.encode("utf-8")
        ET.fromstring(b)
        return b
    def common(kind,name):
        tail = "application/vnd.openxmlformats-officedocument."+kind
        return [("[Content_Types].xml",xml(
            f'<Types xmlns="{types}"><Default Extension="xml" ContentType="application/xml"/>'
            '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
            f'<Override PartName="/{name}" ContentType="{tail}.main+xml"/></Types>'),8),
            ("_rels/.rels",xml(f'<Relationships xmlns="{rel}"><Relationship Id="rId1" '
                f'Type="{office}/officeDocument" Target="{name}"/></Relationships>'),0)]
    text = "第七次复核　存储记录 0857"
    document = common("wordprocessingml.document","word/document.xml")+[
        ("word/document.xml",xml(f'<w:document xmlns:w="{word}"><w:body><w:p><w:r>'
            f'<w:t>{text}</w:t></w:r></w:p></w:body></w:document>'),8)]
    book = common("spreadsheetml.sheet","xl/workbook.xml")+[
        ("xl/workbook.xml",xml(f'<workbook xmlns="{excel}" xmlns:r="{office}"><sheets>'
            '<sheet name="一期" sheetId="1" r:id="rId1"/></sheets></workbook>'),8),
        ("xl/_rels/workbook.xml.rels",xml(f'<Relationships xmlns="{rel}"><Relationship Id="rId1" '
            f'Type="{office}/worksheet" Target="worksheets/sheet1.xml"/></Relationships>'),8),
        ("xl/worksheets/sheet1.xml",xml(f'<worksheet xmlns="{excel}"><sheetData><row r="1">'
            '<c r="A1"><v>7301</v></c></row></sheetData></worksheet>'),8)]
    book[0]=(book[0][0],book[0][1].replace(b"</Types>",b'<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>'),8)
    return [archive(document),archive(book,force=True)],(text,"7301")


def case(exe,archives,kind,expected=()):
    image = bytearray(b"!"*508)
    lookup,answer = {},{}
    empty = 0
    for whole in archives:
        with ZipFile(BytesIO(whole)) as z:
            assert z.testzip() is None
            items = z.infolist()
            for i,item in enumerate(items):
                plain = z.read(item)
                if not plain:
                    empty += 1
                    continue
                lo = item.header_offset
                hi = items[i+1].header_offset if i+1<len(items) else z.start_dir
                base = len(image)+lo
                lookup[base] = (item.filename,plain)
                answer[base] = whole[lo:hi]
            image.extend(whole[:z.start_dir])
            image.extend(b"!"*131)
    raw = bytes(image)
    assert not trial(exe,raw,["zip"])[2]
    with TemporaryDirectory() as tmp:
        job = Pair(exe,Path(tmp),raw)
        p = job.plan(*ARGS,"--report-only","--save-index","--window",512)
        listing = job.run(p)
        assert not listing.get("receipts")
        key = listing["summary"]["index_id"]
        q = job.plan(*ARGS,"--from-index",key,"--window",512)
        r = job.run(q)
        assert r["summary"]["reused_index"]==key
        found = outcomes(r["candidates"],r["receipts"],answer)
        job.src.rename(job.root/"offline")
        seal = verify_all(job,q,r)["snapshot"]
        out = job.target/("job-"+q["id"])
        saved = snapshot(out),snapshot(job.work)
        contents = {}
        classes = 0
        for pos,who in found.items():
            name,data = lookup[pos]
            result = read(job,q,seal,who,len(answer[pos]),len(data),True)
            body = base64.b64decode(result["data_base64"],validate=True)
            assert result["record_sha256"]==digest(answer[pos])
            assert result["expanded_sha256"]==digest(data) and body==data
            assert "name" not in result and "path" not in result
            if kind=="xml":
                element = ET.fromstring(body)
                if name.endswith("/document.xml"):
                    contents["paragraph"] = element.find(".//{*}t").text
                if name.endswith("/sheet1.xml"):
                    contents["cell"] = element.find(".//{*}v").text
            elif name.endswith(".class"):
                assert body.startswith(b"\xca\xfe\xba\xbe")
                classes += 1
        if kind=="xml":
            assert contents==dict(zip(("paragraph","cell"),expected,strict=True))
        assert saved==(snapshot(out),snapshot(job.work))
        print("FC03i",kind,len(archives),len(found),empty,sum(map(len,answer.values())),
              sum(len(b) for n,b in lookup.values()),classes,len(contents),flush=True)
    if kind=="xml":
        # A known gap reaches the body of just one member. This also
        # leaves a complete, independent worksheet in the next package.
        target, = [k for k,(name,data) in lookup.items() if name=="word/document.xml"]
        rest = {k:v for k,v in answer.items() if k!=target}
        _,cs,rs = trial(exe,raw,["zip-entry"],"--gap",f"{target+len(answer[target])-1}:1","--allow-partial")
        outcomes(cs,rs,rest)
        print("FC03i gap",len(rest),sum(map(len,rest.values())),flush=True)


if __name__=="__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve(strict=True)
    xml,expected = parts()
    case(exe,xml,"xml",expected)
    if os.getenv("DRE_JARS"):
        archives = []
        for name in ("slf4j-api-1.7.32.jar","jrt-fs.jar"):
            path, = [p for p in Path(os.environ["DRE_JARS"]).rglob(name) if p.is_file() and not p.is_symlink()]
            archives.append(path.read_bytes())
        case(exe,archives,"jar")
