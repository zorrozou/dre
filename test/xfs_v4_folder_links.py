"""XF07z. Preserve child directory labels when a whole live list cannot fit."""
import os
from pathlib import Path
import sys
from tempfile import TemporaryDirectory

from acceptance import cli
from directory import tree
from restart import Job as Restart
from storage import striped
from ext4 import kernel_image, tool
from xfsbackup import field
from xfsdevices import require_lab, write_at
from xfs_v4_catalog import ASK, Probe
from xfs_v4_leaf import name_hash

TAG = "XF07z"
NAMES = ("north","south")
GONE = (7,16)


class Sample:
    def __init__(self, kind):
        m = {}
        self.raw = x = kernel_image("xfs-groups-v4-links-"+kind, m)
        self.kind = kind
        self.root, self.parent, *self.children = m["roots"]
        self.ids, self.invoices = m["entries"], m["invoices"]
        self.ordinary = [f"live-{i:05d}" for i in range(35002) if i not in (37,34600)]
        assert len(set(self.ids)) == len(self.ordinary) == 35000
        self.block = field(x,4)
        k = field(x,48,8)
        self.log = ((k>>x[124])*field(x,84)+k%(1<<x[124]))*self.block

    def oracle(self, path):
        def listing(ino):
            data = tool("xfs_db","-f","-r","-c",f"inode {ino}","-c","ls",path).decode()
            return {v[-2]: (int(v[1]),int(v[3],16)) for line in data.splitlines()
                    if (v:=line.split()) and v[-1]=="(good)"}
        live = listing(self.parent)
        assert len(live) == 35004
        for name, inode in zip(self.ordinary,self.ids,strict=True):
            assert live.pop(name) == (inode,name_hash(name))
        self.labels = {}
        for name, child, ids in zip(NAMES,self.children,self.invoices,strict=True):
            assert live.pop(name)==(child,name_hash(name))
            entries = listing(child)
            assert entries.pop("..")[0] == self.parent and entries.pop(".")[0] == child
            for i, inode in enumerate(ids):
                key = f"invoice-{i:03d}.csv"
                present = entries.pop(key,None)
                if i in GONE:
                    assert present is None
                    self.labels["catalog/"+name+"/"+key] = inode
                else:
                    assert present == (inode,name_hash(key))
            assert not entries
        assert live[".."][0] == self.root and live["."][0] == self.parent


class Check(Probe):
    def browse(self,ref,d,live):
        s = self.s
        info, rows = tree(self.exe, ref, d)
        assert d["status"]=="partial" and not d["unmatched_leaves"]
        assert info["directories"] == 4 and info["detached"] == 0
        assert info["generated"] == (0 if live else 3)
        assert len(d["entries"]) == (51 if live else 4)
        assert d["suppressed_names"] == (35000 if live else 0)
        assert all(not e["display"].startswith("live-") for e in d["entries"])
        args = ("query",*ref,"--directory-tree","--hint-state","deleted")
        cohort = cli(self.exe,*args,"--hint-under",s.parent,"--hint-chain","rooted" if live else "gapped")
        assert cohort["rows"]==4
        assert not cli(self.exe,*args,"--hint-parent",s.parent)["rows"]
        deleted = [r for r in rows if r["state"]=="deleted"]
        assert deleted == cohort["entries"]
        if live:
            assert {x["display_path"]:int(x["object"]) for x in deleted} == s.labels
            assert any("35000 live names withheld, 2 corroborated directory names retained" in i["reason"] for i in d["issues"])
            for i,name in enumerate(NAMES):
                e, = [x for x in d["entries"] if x["display"]==name]
                assert e["target"]=="allocated" and e["kind"]=="directory" and e["evidence"]=="row"
                assert e["object"] == str(s.children[i]) and e["slot"]["name_hash"] == f"{name_hash(name):08x}"
                p = d["pages"][e["page"]]
                assert p["owner"] == str(s.parent) and p["kind"]=="leaf-data"
                pos = e["offset"]
                assert field(s.raw,pos,8)==s.children[i]
                assert s.raw[pos+8]==len(name) and s.raw[pos+9:pos+9+len(name)] == name.encode()
                assert field(s.raw,pos+e["slot"]["length"]-2,2)==pos-p["offset"]
        else:
            for i,child in enumerate(s.children):
                assert {int(x["object"]) for x in deleted if x["parent"]==str(child)}=={s.invoices[i][j] for j in GONE}
            assert all(x["display_path"].startswith("[directory-") for x in deleted)

    def compare(self, prior):
        current = self.exe
        hidden, n = self.run(*self.log,review=True)
        live, m = self.run(*self.log,"--include-live",review=True)
        if prior:
            self.exe = prior
            before, a = self.run(*self.log)
            old, b = self.run(*self.log,"--include-live")
            self.exe = current
            assert n == a and m == b
            assert before["entries"] == hidden["entries"] and before["pages"] == hidden["pages"]
            assert old["pages"] == live["pages"] and old["suppressed_names"]==35002
            assert [x for x in live["entries"] if x["display"] not in NAMES] == old["entries"]
            assert len(old["entries"])==49
            print("folder links prior",self.s.kind,49,51,n,m)
        print(TAG,"links",self.s.kind,len(self.s.ids),len(live["entries"]),len(hidden["entries"]),len(self.s.labels))
        return live

    def controls(self,d):
        s = self.s
        parent = [x for x in d["entries"] if x["display"] in NAMES]
        assert len(parent)==2
        first, second = sorted(parent,key=lambda x:x["display"])
        a=first["offset"]
        b=second["offset"]
        child, = [p for p in d["pages"] if p["owner"]==first["object"]]
        assert child["kind"]=="block" and field(s.raw,child["offset"]+32,8)==s.parent
        for at, value, wanted in (
            (a, s.raw[b:b+8], set()),
            (a+9+len("north"), b"\x01", {"south"}),
            (child["offset"]+32, s.root.to_bytes(8,"big"), {"south"}),
            (b, None, set()),
        ):
            try:
                opts = []
                if value is not None:
                    assert s.raw[at:at+len(value)]!=value
                    write_at(self.path,at,value)
                else:
                    opts = ["--gap",f"{at}:1"]
                page,_=self.run("--include-live",*opts)
                assert {x["display"] for x in page.get("entries") or [] if x["display"] in NAMES}==wanted, at
                assert sum(x["target"]=="deleted" for x in page["entries"])==4
            finally:
                if value is not None:
                    write_at(self.path,at,s.raw[at:at+len(value)])
        need = len(d["entries"])+len(d["pages"])
        for page in d["pages"]:
            if "mapping" in page:
                need += len(page["mapping"]["blocks"])
            if "node" in page:
                node = page["node"]
                need += 1+len(node["leaves"])+len(node.get("branches",[]))
        for diff in (0,1,2,3):
            data = self.run(*self.log,"--include-live","--max-candidates",need-diff,fail=diff==3)
            if diff==0:
                assert data[0]==d
            elif diff!=3:
                assert len(data[0]["entries"])==49 and data[0]["suppressed_names"]==35002
                assert not [x for x in data[0]["entries"] if x["display"] in NAMES]
        assert self.run(*self.log,"--include-live")[0]==d
        print(TAG,"safety",4,4,2,0)

    def restart(self,worker,baseline):
        s=self.s
        lead=513
        packed=bytes(lead)+s.raw+bytes(-(lead+len(s.raw))%(4<<20))
        doc=striped(self.root,packed,1<<20,4)
        args=(*ASK,"--include-live","--read",f"{lead}:{len(s.raw)}")
        for stage in ("created","done"):
            j=Restart(self.exe,worker,self.root/stage,doc,args)
            p=j.plan()
            j.stop(p,stage)
            for _ in range(2):
                j.call("resume",p)
                result=j.report(p)
                assert result["directories"]==baseline
                assert result["summary"]["written"]==0 and not list(j.out.iterdir())
        print(TAG,"restart",4,lead,2,2,flush=True)


if __name__ == "__main__":
    require_lab()
    exe = Path(sys.argv[1]).resolve()
    prior = Path(sys.argv[2]).resolve() if len(sys.argv)>2 else None
    for kind in ("mid","large"):
        with TemporaryDirectory() as tmp:
            q = Check(exe,Sample(kind),Path(tmp))
            baseline = q.compare(prior)
            if kind=="mid":
                q.controls(baseline)
                if os.getenv("DRE_RESTART_TEST"):
                    q.restart(Path(os.environ["DRE_RESTART_TEST"]).resolve(),baseline)
            assert q.path.read_bytes() == q.s.raw
        del q
