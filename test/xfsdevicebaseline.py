"""Private evidence. Compare the same fresh file pair without publishing inputs."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import tempfile

from baseline import run_one, save
from xfsdevices import create, originals, require_lab, spec, trial, validate, listing


def digest_file(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f,"sha256").hexdigest()


def score_manifest(work, targets):
    path = work/"out"/"manifest.json"
    matched,named = set(),set()
    if not path.is_file() or path.is_symlink():
        return matched,named
    for item in json.loads(path.read_text()).get("entries",[]):
        body = work/"out"/item["file"]
        if not body.resolve().is_relative_to(path.parent) or body.is_symlink() or not body.is_file():
            continue
        if body.stat().st_size>1<<20:
            continue
        found = targets.get(body.read_bytes())
        if found is not None:
            matched.add(found)
            if item.get("tree")=="tree/"+found:
                named.add(found)
    return matched,named


def compare(opts,base,mode):
    root = base/mode
    root.mkdir()
    create(root,mode)
    image = root/"image"
    device = "rt" if mode=="rt" else "log"
    aux = root/device
    files = originals(mode)
    labels = {b:key for key,b in files.items()}
    (root/"originals").mkdir()
    for key,b in files.items():
        (root/"originals"/Path(key).name).write_bytes(b)
    copy = digest_file(aux)
    save(root/"truth.json",dict(data=digest_file(image),member=copy,mode=mode,
                                files={k:hashlib.sha256(b).hexdigest() for k,b in files.items()}))
    result = {}
    for name in ("missing-"+device,device):
        work = "previous-"+name
        p = run_one(image,work,[opts.runner,opts.tool,name,"$OUT","$INPUT"],
                    files,lambda rel:not rel.endswith((".json",".csv",".txt",".log")),create=True)
        assert digest_file(aux)==copy and (aux.stat().st_mode&0o777)==0o400
        found,paths = score_manifest(root/work,labels)
        assert found.issubset(p["confirmed"])
        result[name] = dict(status=p["exit"],matches=sorted(found),paths=sorted(paths))
        print("legacy",mode,name,p["exit"],len(found),len(paths),flush=True)
    missing = listing(opts.dre,root,spec(root,None))
    save(root/"missing.json",missing)
    if mode=="rt":
        assert "realtime member unavailable" in str(missing["filesystems"])
        assert len(missing["candidates"])==40 and all(c.get("readable",0)==0 for c in missing["candidates"])
    else:
        assert not missing.get("candidates")
    r,b = trial(opts.dre,root,spec(root,None,rt="rt") if mode=="rt" else spec(root))
    save(root/"engine.json",r)
    validate(r,b,mode)
    mapping = {receipt["candidate_id"]:labels[body] for receipt,body in zip(r["receipts"],b,strict=True)}
    exact = sorted(mapping.values())
    path_hits = sorted(mapping[x["id"]] for x in r["candidates"]
                       if mapping[x["id"]] in [l["path"] for l in x["file"].get("links",[])])
    result["engine"] = dict(matches=exact,paths=path_hits,status=r["summary"]["status"],
                            lost=sorted(set(result[device]["matches"])-set(exact)),
                            lost_paths=sorted(set(result[device]["paths"])-set(path_hits)))
    if mode=="clean":
        from xfsresidue import compare as residue
        estimates,fragments = residue(opts.dre,root)
        previous = set(result["missing-log"]["matches"])
        missed = sorted(previous-set(estimates))
        result["residue"] = dict(estimated=estimates,untrimmed=sorted(fragments),missed=missed)
        print("no log legacy",len(previous),"trim",len(estimates),"raw coverage",
              len(fragments),"missed legacy",missed,flush=True)
    save(root/"score.json",result)
    print("same pair",mode,"legacy",len(result[device]["matches"]),len(result[device]["paths"]),
          "new",len(exact),len(path_hits),"missed",len(result["engine"]["lost"]),
          "missed paths",len(result["engine"]["lost_paths"]),flush=True)
    return result


def main():
    require_lab()
    parser = argparse.ArgumentParser()
    for key in ("evidence","runner","tool","versions","dre"):
        parser.add_argument("--"+key,type=Path,required=True)
    parser.add_argument("--mode",choices=["log","clean","rt"],default="log")
    opts = parser.parse_args()
    for key,value in vars(opts).items():
        if isinstance(value,Path):
            setattr(opts,key,value.resolve(strict=True))
    os.umask(0o077)
    root = Path(tempfile.mkdtemp(prefix="xfs-members-",dir=opts.evidence))
    print("private evidence",root,flush=True)
    save(root/"versions.json",dict(legacy=opts.versions.read_text().splitlines(),
         executable=digest_file(opts.tool),dre=digest_file(opts.dre)))
    scores = compare(opts,root,opts.mode)
    if scores.get("residue",{}).get("missed"):
        raise SystemExit("review residual comparison")
    if scores["rt" if opts.mode=="rt" else "log"]["status"]!=0 or scores["engine"]["lost"] or scores["engine"]["lost_paths"]:
        raise SystemExit("check comparison")


if __name__=="__main__":
    main()
