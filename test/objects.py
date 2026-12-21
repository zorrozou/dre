"""Check object-map adapters against fresh unmounted formatter output only."""
from pathlib import Path
import hashlib
import os
import re
import subprocess
from tempfile import TemporaryDirectory
from offlinecut import run


def make(root,name,mib):
    path=root/name
    with path.open("xb") as fd:
        fd.truncate(mib<<20)
    return path


def digest(path):
    with path.open("rb") as fd:
        return hashlib.file_digest(fd,"sha256").digest()


if __name__=="__main__":
    if not __debug__ or os.geteuid()==0 or os.getenv("DRE_REMOTE_LAB")!="1":
        raise RuntimeError("only in an unprivileged designated lab")
    with TemporaryDirectory() as d:
        root=Path(d).resolve()
        container="4594c852-b1ac-4dde-8b21-4c3d9bef6bbd"
        volume="a1ad1726-9ee5-43ad-87f2-ab7d0190390d"
        for size,opts in ((128,[]),(256,["-s"])):
            img=make(root,"a"+str(size),size)
            run("mkapfs",*opts,"-L","Golden","-U",container.upper(),"-u",volume.upper(),img)
            img.chmod(0o400)
            run("apfsck",img)
            text=run("fsapfsinfo",img)
            assert container in text and volume in text and "Golden" in text
            assert re.search(r"Number of volumes\s*:\s*1\b",text)
            assert re.search(r"Number of snapshots\s*:\s*0\b",text)
            assert ("APFS_INCOMPAT_NORMALIZATION_INSENSITIVE" if opts else "APFS_INCOMPAT_CASE_INSENSITIVE") in text
        for size in (1024,2048,4096):
            img=make(root,"n"+str(size),128)
            run("mkfs.nilfs2","-K","-b",str(size),"-B","256","-L","Recovery","-q",img)
            img.chmod(0o400)
            text=run("nilfs-tune","-l",img)
            for label,value in (("Block size",size),("Last checkpoint #",1),("DAT entry size",32),
                                ("First data block",4096//size),("Last block address",4096//size)):
                assert re.search(r"^"+re.escape(label)+r":\s*"+str(value)+r"$",text,re.M),label
        before={p:digest(p) for p in root.iterdir()}
        subprocess.run(["go","test","-count=1","-v","-run","^TestFormattedObjects$","./examples/objects"],
                       check=True,timeout=90,env=dict(os.environ,DRE_OBJECT_DIRECTORY=str(root)))
        assert before=={p:digest(p) for p in root.iterdir()}
        print("COW checked 2 fresh APFS and 3 NILFS2 images without source changes")
