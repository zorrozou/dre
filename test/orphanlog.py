"""A single, sealed transaction from an ext4 which was later reformatted."""
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

from acceptance import digest
from extmeta import block_size, crc, fix_inode, inode, inode_seed, put16, put32, u16, u32
from formerlog import args, reformat
from initial import replace_volume
from journalring import be, put
from oldorphans import pages, volume_id, want
from orphans import snapshot
from restart import Job as Restart, compare
from selectfiles import Job
from storage import striped
from xfsdevices import require_lab, write_at

METHOD = "prior-orphan-log"
MAGIC = 0xc03b3998
B = 4096


def block(number):
    return slice(number*B,(number+1)*B)


def install_ext4(raw,compact=False):
    require_lab()
    with tempfile.TemporaryDirectory() as tmp:
        image = Path(tmp)/"reformatted"
        with image.open("xb") as out:
            out.write(raw)
        assert image.is_file() and not image.is_symlink()
        flags = "^has_journal,metadata_csum_seed,64bit,^sparse_super2"
        if compact:
            flags+=",^resize_inode,^flex_bg"
        cmd = ["mkfs.ext4","-q","-F","-b","1024","-g","6144","-N","512",
               "-I","256","-O",flags,"-E","nodiscard,lazy_itable_init=0",image]
        result = subprocess.run(cmd,capture_output=True,timeout=120)
        assert result.returncode==0,result.stderr[-400:]
        return image.read_bytes()


class Capture:
    def __init__(self,mode="prior4k"):
        require_lab()
        raw,ids = snapshot(mode)
        assert block_size(raw)==B
        self.raw,self.ids,self.want = raw,ids,want(mode,ids)
        self.uuid = volume_id(raw)
        self.salt = crc(raw[1128:1144])
        self.listno = u32(raw,1664)
        self.group = 1
        self.tables = sorted({inode(raw,n)//B for n in [self.listno,*self.want]})
        self.changed = [i for i in pages(raw) if any(raw[i*B:(i+1)*B-8])]
        assert self.changed
        self.nodes = []
        at = inode(raw,ids["large"])
        if mode=="priortree":
            assert u16(raw,at+46)==1
            self.nodes = [u32(raw,at+56)]
        self.large = ids["large"]
        self.short = ids["short"]
        self.empty = ids["empty"]
        self.blocks = [self.group,*self.tables,*self.changed,*self.nodes]
        self.log = u32(raw,1024+288)
        self.length = u32(raw,1024+332)//B
        assert self.length>=1024 and u16(raw,1024+270)==1
        assert u16(raw,1024+284)==self.length
        assert be(raw,self.log*B)==MAGIC

    def target(self,n=None):
        if n is None:
            n = self.large
        gen = u32(self.raw,inode(self.raw,n)+100)
        return "--expect-extent-sha256",f"{n}:{gen}:{len(self.want[n])}:{digest(self.want[n])}"

    def physical(self,n):
        at = inode(self.raw,n)
        assert u16(self.raw,at+46)==0
        return u32(self.raw,at+60)

    def seal(self,records,seq,problem):
        desc = bytearray(B)
        struct.pack_into(">III",desc,0,MAGIC,1,seq)
        values = [desc]
        pos = 12
        tagseed = crc(desc[8:12],self.salt)
        for i,(addr,b) in enumerate(records):
            flags = (8 if i+1==len(records) else 0) | (2 if i else 0)
            if be(b,0)==MAGIC:
                flags|=1
                b = bytes(4)+b[4:]
            struct.pack_into(">IIII",desc,pos,addr,flags,0,crc(b,tagseed)^(i==0 and problem=="tag"))
            pos+=16
            if not i:
                desc[pos:pos+16] = self.raw[1128:1144]
                pos+=16
            values.append(b)
        put(desc,B-4,crc(desc,self.salt)^(problem=="descriptor"))
        commit = bytearray(B)
        struct.pack_into(">III",commit,0,MAGIC,2,seq)
        put(commit,16,crc(commit,self.salt)^(problem=="commit"))
        return values+[commit]

    def log_bytes(self,problem="ok"):
        # Only checksummed pages from a single frozen image. Slot ordering,
        # sequence, descriptor, tags and commit are constructed in this test.
        raw = self.raw
        data = bytearray(raw)
        blocks = self.blocks.copy()
        at = inode(raw,self.large)
        if problem=="missing-table":
            blocks.remove(at//B)
        if problem=="missing-list":
            blocks = [n for n in blocks if n not in self.changed]
        if problem=="missing-gdt":
            blocks.remove(self.group)
        if problem=="missing-index":
            blocks.remove(self.nodes[0])
        if problem=="list-crc":
            data[(self.changed[-1]+1)*B-1]^=1
        if problem=="member-crc":
            data[at+124]^=1
        if problem=="gdt-crc":
            data[B+30]^=1
        if problem=="linked":
            put16(data,at+26,1)
            fix_inode(data,self.large)
        if problem in ("alias","past-end","journal","metadata","list"):
            new = {"alias":self.physical(self.short),"past-end":len(raw)//B,
                   "journal":self.log,"metadata":at//B,"list":self.changed[0]}[problem]
            put32(data,at+60,new)
            fix_inode(data,self.large)
        if problem=="page-elsewhere":
            src = self.changed[0]
            dest = self.log-1
            assert dest not in pages(raw)
            page = bytearray(data[block(src)])
            put32(page,B-4,crc(page[:-8],crc(struct.pack("<Q",dest),inode_seed(raw,self.listno))))
            data[block(dest)] = page
            blocks = [dest if n==src else n for n in blocks if n not in self.changed[1:]]
        if problem=="duplicate":
            blocks.append(blocks[-1])
        records = [(n,data[block(n)]) for n in blocks]
        log = bytearray(self.length*B)
        seq = 0xffffffff if problem=="wrap" else 83
        start = self.length-2 if problem=="wrap" else 11
        def store(pages):
            nonlocal start
            for pg in pages:
                assert len(pg)==B
                log[block(start)] = pg
                start = 1 + start%(self.length-1)
        event = self.seal(records,seq,problem)
        store(event)
        if problem=="duplicate-seq":
            saved = start
            start+=3
            store(event)
            start = saved
        if problem=="later":
            seq+=1
            store(self.seal([(at//B,raw[block(at//B)])],seq,"ok"))
        if problem=="revoke":
            seq+=1
            rev = bytearray(B)
            struct.pack_into(">IIIIQ",rev,0,MAGIC,5,seq,24,at//B)
            put(rev,B-4,crc(rev,self.salt))
            store([rev,self.seal([],seq,"ok")[-1]])
        head = 0 if problem=="no-head" else start+(problem=="head")
        sb = bytearray(1024)
        for off,value in [(0,MAGIC),(4,4),(12,B),(16,self.length),(20,1),(24,(seq+1+(problem=="sequence"))&0xffffffff),
                          (40,19),(64,1),(88,head)]:
            put(sb,off,value)
        sb[80] = 4
        sb[48:64] = raw[1128:1144]
        put(sb,252,crc(sb))
        log[:1024] = sb
        return bytes(log)

    def replace(self,fmt):
        data = bytearray(self.raw)
        self.image_log = slice(self.log*B,(self.log+self.length)*B)
        data[self.image_log] = self.log_bytes()
        for b in self.tables+self.changed+self.nodes:
            data[block(b)] = bytes(B)
        if fmt=="ext4":
            new = install_ext4(data)
        elif fmt=="xfs":
            new = replace_volume(data,"xfs-4")
        else:
            new = reformat(data,fmt)
        assert new[self.image_log]==data[self.image_log]
        return new


def confirm_fragments(r,values,source):
    found = {}
    for c in r["candidates"]:
        file = c["file"]
        n = int(file["key"]["object"])
        assert n in source.want and not file.get("links")
        assert c["version"].startswith("prior-orphan-jbd2-")
        assert any(a["check"]=="prior orphan transaction" and "of 32" in a["reason"] for a in file["evidence"])
        assert any(a["check"]=="prior inode transaction" and a["result"]=="same commit"
                   for a in file["evidence"])
        if source.want[n]:
            assert file["require_partial"] and c["grade"]=="partial" and c["disposition"]=="fragments"
        else:
            assert c["grade"]==c["disposition"]=="mapped"
        seq = sorted((item["logical"]["offset"],value)
                     for item,value in zip(r["receipts"],values,strict=True) if item["candidate_id"]==c["id"])
        data = bytearray()
        for pos,value in seq:
            assert pos==len(data)
            data.extend(value)
        assert seq and n not in found
        found[n] = bytes(data)
    assert found==source.want


def confirm_target(r,b,source):
    assert b==[source.want[source.large]],r["filesystems"]
    [obj] = r["candidates"]
    assert obj["file"]["require_digest"] and not obj["file"].get("require_partial")
    assert obj["grade"]==obj["disposition"]=="mapped" and obj["checked_sha256"]==digest(b[0])
    assert any(x["check"]=="expected extent" and x["result"]=="matched" for x in obj["file"]["evidence"])


def verify(exe,c,fmt):
    img = c.replace(fmt)
    with tempfile.TemporaryDirectory() as tmp:
        job = Job(exe,Path(tmp),"ext4",img)
        opts = args(c.uuid,fmt,METHOD)
        r,b = job.run(*opts)
        assert b==[b""] and sum(row["grade"]=="partial" and row["disposition"]=="withheld"
                               for row in r["candidates"])==2
        r,b = job.run(*opts,"--allow-partial")
        confirm_fragments(r,b,c)
        r,b = job.run(*opts,*c.target())
        confirm_target(r,b,c)
        if fmt=="ext4":
            r,b = job.run(*opts,"--list-only","--save-index")
            assert not b and len(r["candidates"])==3 and all(c["grade"]=="listed" for c in r["candidates"])
            idx = r["summary"]["index_id"]
            r,b = job.run(*opts,"--from-index",idx,"--allow-partial")
            assert r["summary"]["reused_index"]==idx
            confirm_fragments(r,b,c)
            r,b = job.run(*opts,"--match-sha256",digest(c.want[c.large]))
            assert not b
    print("ET06b.7",fmt,len(c.want),sum(map(len,c.want.values())),"reference bytes",flush=True)
    return img


def boundaries(exe,c,img,mode):
    opts = args(c.uuid,"ext4",METHOD)
    first = c.log*B
    attempts = 0
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        job = Job(exe,root,"ext4",img)
        path = root/"source"
        def test(problem,selector=None,extras=(),changes=(),hit=False):
            nonlocal attempts
            changes = list(changes)
            if problem:
                changes.append((first,c.log_bytes(problem)))
            for start,b in changes:
                write_at(path,start,b)
            try:
                r,b = job.run(*opts,*(selector or c.target()),*extras)
                if hit:
                    confirm_target(r,b,c)
                else:
                    assert not b,(problem,r.get("receipts"))
            finally:
                for start,b in changes:
                    write_at(path,start,img[start:start+len(b)])
            attempts+=1
        if mode=="priortree":
            test("missing-index")
        if mode=="priorsmall":
            test(None,c.target(c.short))
        if mode=="prior4k":
            for problem in ("missing-table","missing-gdt","missing-list","list-crc","member-crc","gdt-crc",
                            "linked","past-end","journal","metadata","list","page-elsewhere","duplicate",
                            "duplicate-seq","later","revoke","no-head","head","sequence","descriptor","commit","tag"):
                test(problem)
            test("wrap",hit=True)
            value = c.target()[1].split(":")
            for index in range(3):
                fields = value.copy()
                fields[index] = str(int(fields[index])+1)
                test(None,(c.target()[0],":".join(fields)))
            test(None,(c.target()[0],":".join([*value[:3],"0"*64])))
            for offset in [first,first+11*B,first+12*B,first+(12+len(c.blocks))*B,c.physical(c.large)*B+100]:
                test(None,extras=("--gap",f"{offset}:1"))
            start = c.physical(c.large)*B
            test(None,changes=[(start+37,bytes([img[start+37]^1]))])
            # Even the correct checksum of the other inode's current data
            # cannot authorize an alias within the old list.
            start = c.physical(c.short)*B
            part = img[start:start+len(c.want[c.large])]
            test("alias",(c.target()[0],":".join([*value[:3],digest(part)])))
            test("alias")
        assert path.read_bytes()==img
    print("ET06b.7",mode,attempts,"controls",flush=True)
    return attempts


def restart(exe,c,img):
    opts = args(c.uuid,"ext4",METHOD)
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        spec = striped(root,b"A"*513+img+b"B"*((4<<20)-513),1<<20,4)
        for target in (True,False):
            ref = None
            stages = ("listing-batch","validated","reserved","writing","published") if target else (
                "probe","filesystem-batch","validated","writing","published")
            for stage in ("direct",*stages):
                j = Restart(exe,Path(os.environ["DRE_RESTART_TEST"]),root/(stage+str(target)),spec,("--driver","ext4"))
                flags = c.target() if target else ("--allow-partial",)
                p = j.plan(*opts,*flags,"--read",f"513:{len(img)}")
                if stage=="direct":
                    j.call("run",p)
                else:
                    j.stop(p,stage)
                    j.call("resume",p)
                r = j.report(p)
                (confirm_target if target else confirm_fragments)(r,j.files(p,r),c)
                if ref is None:
                    ref = r
                compare(r,ref)
                j.call("resume",p)
                compare(j.report(p),ref)
    print("ET06b.7 four sources, offset 513, five stops per review and digest",flush=True)


def main(exe):
    total = 0
    for mode in ("prior4k","priorsmall","priortree"):
        c = Capture(mode)
        if mode=="prior4k":
            for fmt in ("fat","exfat","ntfs","xfs"):
                verify(exe,c,fmt)
        image = verify(exe,c,"ext4")
        total+=boundaries(exe,c,image,mode)
        if mode=="priortree":
            restart(exe,c,image)
    print("ET06b.7 seven images",total,"controls",flush=True)


if __name__=="__main__":
    main(Path(sys.argv[1]).resolve())
