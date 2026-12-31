"""SN01b. Same object, alternate stream and path scopes on kernel images."""
from hashlib import sha256
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from ext4 import kernel_image,tool
from lvmsnapshot import ext_images
from restart import snapshot
from versions import submit,versions


def put(exe,root,n,raw,driver,directory):
    work=root/"work"
    work.mkdir(exist_ok=True)
    j,p,r,d=submit(exe,root,work,n,raw,("--driver",driver,"--directory",directory,"--include-live"))
    rows={v["candidate_id"]:v for v in r["receipts"]}
    folder=j.target/("job-"+p["id"])
    content={}
    live=[]
    for v in r["candidates"]:
        if v["file"]["status"]!="live":continue
        live.append(v)
        t=rows[v["id"]]
        assert t["verified"]
        stream=v["file"]["key"].get("stream","")
        assert stream not in content
        content[stream]=(folder/t["file"]).read_bytes()
        assert t["sha256"]==sha256(content[stream]).hexdigest()
    assert len(rows)==len(live)==len(list(folder.iterdir()))
    j.src.rename(j.root/"offline")
    j.target.rename(j.root/"archived")
    return p["id"]+"@"+d["snapshot"],live,content


def simple(exe,root,driver,ids,paths,expected,aliases):
    work=root/"work"
    saved=snapshot(work)
    args=(exe,work,ids,paths)
    from versions import compare_brief
    all_rows=compare_brief(*args)
    assert all_rows["rows"]==all_rows["whole"]==sum(len(item) for item in expected)
    assert all_rows["contents"]==len({b for v in expected for b in v.values()})
    assert versions(*args,"--driver",driver,"--status","live")==all_rows
    assert versions(*args,"--status","deleted")["rows"]==versions(*args,"--status","historical")["rows"]==0
    num=all_rows["items"][0]["key"]["object"]
    assert versions(*args,"--object",num)==all_rows
    streams=set(k for v in expected for k in v.keys())
    for name in streams:
        x=versions(*args,"--stream="+name,"--status","live")
        want=[v[name] for v in expected]
        assert x["rows"]==x["whole"]==len(want) and x["contents"]==len(set(want))
        assert len({r["candidate_id"] for r in x["items"]})==1
        assert len({r["job_id"] for r in x["items"]})==len(ids)
        for i,row in enumerate(x["items"]):
            assert row["driver"]==driver and row["key"].get("stream","")==name
            assert row["status"]=="live" and row["paths"]==aliases
            assert row["sha256"]==sha256(want[i]).hexdigest() and row["size"]==len(want[i])
    assert versions(*args,"--stream","NOTES")["rows"]==0
    assert not versions(*args,"--summary","--stream=","--status","live").get("items")
    for opts in (("--status",""),("--status","gone"),("--status","live","--status","historical"),
                 ("--stream=","--stream","notes"),("--stream","n"*1025)):
        versions(*args,*opts,fail=True)
    # Only the confirmed aliases that match the name may leave the search.
    for alias in aliases:
        directory, name = alias.rsplit("/",1)
        same = versions(exe,work,ids,[alias],"--status","live")
        exact = versions(exe,work,ids,[],"--directory",directory,"--name",name,"--status","live")
        assert same == exact and exact["rows"] == all_rows["rows"]
        matched = versions(exe,work,ids,[],"--folder-contains",directory[1:].upper(),"--ignore-case",
                           "--name",name,"--status","live")
        assert matched==same
        assert not versions(exe,work,ids,[],"--folder-contains",directory.upper(),"--name",name)["rows"]
        assert all(row["paths"] == [alias] for row in exact["items"])
        for stream in streams:
            body = expected[0][stream]
            size = len(body)
            hit = versions(exe,work,ids,[],"--name",name.upper(),"--ignore-case","--stream="+stream,
                           "--status","live","--directory",directory,"--min-size",size,"--max-size",size)
            hashes = [sha256(x[stream]).hexdigest() for x in expected if len(x[stream]) == size]
            assert [v["sha256"] for v in hit["items"]] == hashes
    if driver == "xfs":
        assert not versions(exe,work,ids,[],"--folder-contains","ide")["rows"]
        assert not versions(exe,work,ids,[],"--directory","wide","--min-size",0)["rows"]
        broad = compare_brief(exe,work,ids,[],"--suffix","n"*47)
        assert all(row["paths_truncated"] and len(row["paths"]) == 16 for row in broad["items"])
        assert all(x.startswith("medium/") for row in broad["items"] for x in row["paths"])
    if driver == "ntfs":
        absent = versions(exe,work,ids,[],"--name","ALIVE","--ignore-case","--stream","NOTES")
        assert absent["rows"] == 0
    from folders import matrix
    matrix(exe,work,ids,driver,aliases,expected)
    print("RU03i matrix",driver,len(ids),len(aliases),len(streams),all_rows["contents"],flush=True)
    assert snapshot(work)==saved


def ext4(exe,root):
    before,after,first,second=ext_images(root)
    ids=[]
    for i,(raw,want) in enumerate(((before,first),(after,second))):
        key,live,content=put(exe,root,i,raw,"ext4","docs")
        ids.append(key)
        assert content=={"":want}
    simple(exe,root,"ext4",ids,["docs/report"],[{"":first},{"":second}],["docs/report"])
    print("SN01b ext4 2 views, same inode and two payloads",flush=True)


def ntfs(exe,root):
    src=root/"sample.ntfs"
    src.write_bytes(kernel_image("ntfs"))
    payload=root/"body"
    aliases=["project/alive","project/active-link"]
    expected=[]
    ids=[]
    # Modify the named attribute, then only the unnamed attribute. Reopen
    # both names and both streams independently outside the recovery engine.
    for i,(primary,note) in enumerate(((b"live",b"first note"),(b"live",b"other note"),(b"past",b"other note"))):
        payload.write_bytes(note if i<2 else primary)
        tool("ntfscp",*(["-N","notes"] if i<2 else []),src,payload,"/"+aliases[0])
        for alias in aliases:
            assert tool("ntfscat",src,"/"+alias)==primary
            assert tool("ntfscat","-n","notes",src,"/"+alias)==note
        key,live,content=put(exe,root,i,src.read_bytes(),"ntfs","project")
        assert content=={"":primary,"notes":note}
        assert len({x["file"]["key"]["object"] for x in live})==1
        assert len({x["id"] for x in live})==2
        ids.append(key)
        expected.append(content)
    simple(exe,root,"ntfs",ids,aliases,expected,aliases)
    print("SN01b ntfs 3 views, two hard links, two streams, four unique payloads",flush=True)


def xfs(exe,root):
    raw=kernel_image("xfs-tree")
    target=b"".join(bytes([65+i])*4096+(bytes(4096) if i!=40 else b"") for i in range(41))
    names=[folder+"/"+str(i).zfill(4)+"-"+"n"*47 for folder in ("medium","wide") for i in (0,19)]
    names.append("sparse")
    first=target[:4096]
    assert raw.count(first)==1
    at=raw.index(first)
    assert at%4096==0
    ids=[]
    bodies=[]
    for i in range(2):
        if i==1:
            # Synthetic second payload. Preserve all XFS metadata, links and holes.
            changed=bytes([121])*4096
            raw=raw[:at]+changed+raw[at+4096:]
            target=changed+target[4096:]
        key,live,content=put(exe,root,i,raw,"xfs","medium")
        assert content=={"":target}
        f,=live
        assert len(f["content"])==81 and sum(e["state"]=="known_zero" for e in f["content"])==40
        assert len({p["path"] for p in f["file"]["links"] if p["proven"]})==172
        ids.append(key)
        bodies.append(content)
    simple(exe,root,"xfs",ids,names,bodies,names[:2])
    assert not versions(exe,root/"work",ids,names[2:])["rows"]
    by_object=versions(exe,root/"work",ids,[],"--object",f["file"]["key"]["object"])
    assert by_object["rows"]==by_object["whole"]==by_object["contents"]==2
    for row in by_object["items"]:
        assert row["paths_truncated"] and not row.get("name_unconfirmed")
        assert len(set(row["paths"]))==len(row["paths"])==16
        assert all(p.startswith("medium/") for p in row["paths"])
        assert all(p not in names[2:] for p in row["paths"])
    print("SN01b xfs 2 views, 172 names, 40 holes and two selected medium aliases",flush=True)


if __name__=="__main__":
    if not __debug__ or os.getenv("DRE_REMOTE_LAB")!="1" or os.getenv("DRE_PRIVATE_MOUNT")!="1":
        raise SystemExit("Use the isolated lab")
    exe=Path(sys.argv[1]).resolve()
    for task in (ext4,ntfs,xfs):
        with TemporaryDirectory() as folder:task(exe,Path(folder))
