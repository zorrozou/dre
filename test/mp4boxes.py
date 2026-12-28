"""ISO base media boundary and sample tables. Test inputs are locally generated."""
from collections import Counter
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory

from acceptance import digest
from binary import trial
from formatcases import no_export, score
from recordcases import incomplete, restart


def reference_tool(key, *args):
    env = dict(os.environ)
    if lib := env.get("DRE_FFLIB"):
        env["LD_LIBRARY_PATH"] = lib+":"+env.get("LD_LIBRARY_PATH","")
    return subprocess.check_output([os.environ[key], "-hide_banner", "-loglevel", "error",
                                   *args], env=env, timeout=30)


def independent(fragments=False):
    """Mux synthetic silence and flat fields. Compare FFprobe sample positions."""
    items = {}
    total = 0
    layouts = Counter()
    wrapper = [
        ("sound.m4a", ["-map","0:a", "-c:a","aac"]),
        ("picture.mp4", ["-map","1:v","-c:v","mpeg4","-g","2"]),
        ("both.mp4", ["-map","1:v","-map","0:a","-c:v","libx264","-g","3","-c:a","aac"]),
        ("studio.mov", ["-map","0:a","-c:a","pcm_s16le"]),
        ("phone.3gp", ["-map","1:v","-c:v","mpeg4","-g","2"]),
    ]
    if fragments:
        wrapper = wrapper[:3]
    with TemporaryDirectory() as tmp:
        for length in ("0.32", "0.71", "1.03"):
            for option in (("empty_moov+frag_keyframe","empty_moov+frag_keyframe+default_base_moof")
                           if fragments else ("","faststart")):
                for ext, codecs in wrapper:
                    key=f"{length}-{option}-{ext}"
                    path=Path(tmp)/key
                    reference_tool("DRE_FFMPEG", "-nostdin", "-n", "-filter_threads", "1",
                                   "-f", "lavfi", "-i", "anullsrc=r=16000:cl=mono",
                                   "-f", "lavfi", "-i", "color=black:s=176x144:r=12",
                                   "-t", length, *codecs, "-threads", "1", "-fflags","+bitexact",
                                   "-flags","+bitexact", *(["-movflags",option] if option else []), path)
                    data=path.read_bytes()
                    assert data[4:8]==b"ftyp"
                    chunks=[]
                    top=[]
                    pos=0
                    while pos < len(data):
                        n, tag = struct.unpack_from(">I4s", data, pos)
                        assert 8 <= n <= len(data)-pos
                        top.append(tag.decode("ascii"))
                        if tag==b"mdat":
                            chunks.append((pos+8,pos+n))
                        pos+=n
                    assert pos==len(data) and chunks and "moov" in top
                    assert ("moof" in top)==fragments
                    layouts[tuple(top)]+=1
                    packets=json.loads(reference_tool("DRE_FFPROBE", "-of","json",
                                      "-show_entries","packet=stream_index,pos,size",path))["packets"]
                    assert packets
                    for rec in packets:
                        start=int(rec["pos"])
                        end=start+int(rec["size"])
                        assert any(a<=start<end<=b for a,b in chunks)
                        total+=1
                    items[key]=data
    print("FFmpeg controls",len(items),len(set(map(digest,items.values()))),sum(map(len,items.values())),
          total,"packets",len(layouts),"layouts",flush=True)
    for tags,count in sorted(layouts.items()):
        print("boxes",count," ".join(tags),flush=True)
    return items


def ui(n):
    return struct.pack(">I", n)


def box(kind, body=b"", wide=False):
    if wide:
        return ui(1)+kind+struct.pack(">Q", len(body)+16)+body
    return ui(len(body)+8)+kind+body


def full(kind, body, flags=0, wide=False):
    return box(kind, ui(flags)+body, wide)


def time_field(kind, value, length, version=0, flags=0):
    width = 4 if version==0 else 8
    return full(kind, (bytes(2*width)+ui(value)).ljust(length-4+3*(width-4),b"\0"),
                version << 24 | flags)


def file_type(wide=False):
    return box(b"ftyp", b"isom"+ui(2)+b"isommp42", wide)


def rows(kind, values, flags=0):
    return full(kind, ui(len(values))+b"".join(values), flags)


def sizes_box(lengths, bits):
    if bits==0:
        assert len(set(lengths))==1
        return full(b"stsz", ui(lengths[0])+ui(len(lengths)))
    if bits==4:
        v=[*lengths]+[0]
        data=bytes((v[i]<<4)+v[i+1] for i in range(0,len(lengths),2))
    else:
        data=b"".join(n.to_bytes(bits//8,"big") for n in lengths)
    return full(b"stsz" if bits==32 else b"stz2",
                ui(0 if bits==32 else bits)+ui(len(lengths))+data)


def metadata(where, lengths, bits, wide=False, version=0, ident=1, fragmented=False, href=1):
    typ=b"co64" if wide else b"stco"
    offset=rows(typ,[p.to_bytes(8 if wide else 4,"big") for p in where])
    desc=rows(b"stsd",[box(b"sowt", bytes(6)+b"\0\1"+bytes(8)+
                            struct.pack(">HHHHI",1,16,0,0,16000<<16))])
    times=rows(b"stts",[ui(len(lengths))+ui(1)] if lengths else [])
    chunks=rows(b"stsc",[ui(i+1)+ui(per)+ui(1) for i,per in
               enumerate([1,len(lengths)-1] if len(where)==2 else ([len(lengths)] if where else []))])
    optional=rows(b"stss",[ui(1)])+rows(b"ctts",[ui(len(lengths))+ui(0)], 1<<24) if lengths else b""
    table=box(b"stbl",desc+times+chunks+sizes_box(lengths,bits)+offset+optional,wide)
    dref=box(b"dinf",rows(b"dref",[full(b"url ",b"",href)]))
    mdia=box(b"mdia",time_field(b"mdhd",16000,24,version)+
             full(b"hdlr",bytes(4)+b"soun"+bytes(13))+box(b"minf",full(b"smhd",bytes(4))+dref+table))
    track=box(b"trak",time_field(b"tkhd",ident,84,version,3)+mdia)
    ext=box(b"mvex",full(b"trex",ui(ident)+ui(1)+ui(1)+ui(4)+ui(0))) if fragmented else b""
    return box(b"moov",time_field(b"mvhd",1000,100,version)+track+ext,wide)


def classic(lengths=(3,6,10), bits=32, before=False, wide=False, version=0,
            split=False, fill=0, href=1, raw=None):
    first=file_type(wide)+box(b"wide" if wide else b"free",bytes(fill))
    data=raw if raw is not None else bytes(sum(lengths))
    assert len(data)==sum(lengths)
    if split is True:
        media=[box(b"mdat",data[:lengths[0]],wide),box(b"mdat",data[lengths[0]:],wide)]
    else:
        media=[box(b"mdat",data,wide)]

    def movie(offset):
        pos=offset+len(first)+(16 if wide else 8)
        at=[pos,pos+(len(media[0]) if split is True else lengths[0])] if split else [pos]
        return metadata(at,lengths,bits,wide,version,href=href)

    info=movie(0)
    if before:
        relocated=movie(len(info))
        assert len(relocated)==len(info)
        return first+relocated+b"".join(media)
    return first+b"".join(media)+info


def fragments(count=2, wide=False, explicit=False, index=True):
    data=file_type()+metadata([],[],32,fragmented=True)
    starts=[]
    for n in range(count):
        off=len(data)
        starts.append(off)
        def part(begin):
            tfhd = full(b"tfhd",ui(1)+(struct.pack(">Q",off) if explicit else b""),
                        1 if explicit else 0x20000)
            tfdt = full(b"tfdt",struct.pack(">Q",n*4),1<<24)
            run = full(b"trun", ui(2)+ui(begin), 1)+full(b"trun",ui(2)+ui(1)+ui(7), 0x200)
            return box(b"moof",full(b"mfhd",ui(n+1))+box(b"traf",tfhd+tfdt+run),wide)
        m=part(len(part(0))+(16 if wide else 8))
        data+=m+box(b"mdat",bytes(16),wide)
    if index:
        tfra=full(b"tfra",ui(1)+ui(0)+ui(count)+
                  b"".join(ui(i*4)+ui(p)+b"\1\1\1" for i,p in enumerate(starts)))
        data+=box(b"mfra",tfra+full(b"mfro",ui(len(tfra)+24)))
    return data


def samples():
    return {
        "basic":classic(), "64-bit":classic(wide=True), "header-first":classic(before=True),
        "new-times":classic(version=1), "two-extents":classic(split=True), "two-chunks":classic(split="within"),
        "short":classic(bits=4), "short-even":classic((2,4,6,8),bits=4,split=True),
        "bytes":classic(bits=8), "words":classic((1,256,65535),bits=16,wide=True),
        "constant":classic([8]*5,bits=0,before=True,split=True),
        "padding":classic(before=True,fill=9001), "suffix":classic()+box(b"skip",bytes(61)),
        "uuid":classic()+box(b"uuid",bytes(19),True),
        "fragmented":fragments(), "wide-fragments":fragments(3,wide=True),
        "indexed":fragments(5,explicit=True), "local":fragments(1,index=False),
    }


def edited(raw, at, data):
    assert 0<=at and at+len(data)<=len(raw) and raw[at:at+len(data)]!=data
    return raw[:at]+data+raw[at+len(data):]


def change(raw, tag, delta, n):
    return edited(raw,raw.index(tag)+delta,ui(n))


def bad(exe, items):
    raw=items["basic"]
    start=raw.index(b"mdat")+4
    pos=items["two-extents"]
    many=items["indexed"]
    fragment=items["fragmented"]
    wide=items["64-bit"]
    targets=[
        file_type(),file_type()+box(b"mdat",bytes(70)),file_type()+box(b"moov"),
        raw[:-1], raw[:raw.index(b"moov")-4], raw+box(b"moov"), raw+box(b"mdat",b"junk"),
        ui(0)+raw[4:],ui(6)+raw[4:],ui(17)+raw[4:],ui(0xffffffff)+raw[4:],
        change(raw,b"ftyp",4,1), change(raw,b"ftyp",12,0),
        change(raw,b"mvhd",16,0),change(raw,b"mdhd",16,0),change(raw,b"tkhd",16,0),
        change(raw,b"stco",12,start-1), change(raw,b"stco",12,start+1),
        change(raw,b"stco",12,raw.index(b"moov")), change(raw,b"stco",12,0xffffffff),
        change(raw,b"stco",8,0xffffffff), change(raw,b"stsc",12,0),change(raw,b"stsc",12,2),
        change(raw,b"stsc",16,0),change(raw,b"stsc",16,0xffffffff),
        change(raw,b"stsc",20,2),change(raw,b"stsd",8,2),
        change(raw,b"stsz",12,20),change(raw,b"stsz",16,0xffffffff),
        change(raw,b"stts",12,4),change(raw,b"stss",12,5),change(raw,b"ctts",12,0),
        change(raw,b"moov",-4,8),change(raw,b"stbl",-4,7),change(raw,b"trak",-4,0),
        change(raw,b"mdia",-4,0xffffffff),change(raw,b"mdat",-4,1),
        classic(href=0), classic(href=2),
        edited(wide,8,b"\xff"*8),edited(wide,wide.index(b"co64")+12,b"\xff"*8),
        edited(wide,wide.index(b"mdat")+4,bytes(8)),
        change(items["bytes"],b"stz2",8,2), change(items["short"],b"stz2",12,1000),
        change(items["constant"],b"stsz",8,0xffffffff),
        change(items["two-chunks"],b"stco",16,start+2),
        change(pos,b"stco",16,start+1),change(pos,b"stsc",24,1),
        change(pos,b"stco",16,pos.rindex(b"mdat")+5),
        change(many,b"trex",4,1),change(many,b"trex",8,25),change(many,b"trex",12,0),
        change(many,b"tfhd",8,2),change(many,b"tfhd",4,0x20001),
        edited(many,many.index(b"tfhd")+12,b"\xff"*8),
        change(many,b"trun",8,0xffffffff),change(many,b"trun",12,0),
        change(many,b"trun",12,0x80000000),
        change(many,b"tfra",8,2),change(many,b"tfra",12,0xffffffff),
        change(many,b"tfra",24,17),change(many,b"mfro",8,12),
        change(fragment,b"mfhd",8,2),change(fragment,b"tfdt",4,1),
        change(fragment,b"tfhd",4,0x30000),change(fragment,b"trun",4,0x405),
        # Both runs still point into media, but the first crosses into the
        # second fragment. A valid data box alone cannot justify it.
        change(fragment,b"trun",12,fragment.rindex(b"mdat")+4-(fragment.index(b"moof")-4)),
    ]
    for n,data in enumerate(targets):
        try:
            no_export(exe,"mp4",data)
        except AssertionError as e:
            raise AssertionError(f"unexpected result at {n}") from e
    print("FC04o",len(targets),"malformed and inconsistent declarations rejected",flush=True)


def bounds(exe, items):
    raw=items["basic"]
    for start in (0, raw.index(b"ftyp"),raw.index(b"mdat"),raw.index(b"moov"),
                  raw.index(b"stco")+12,raw.index(b"stts")+12,raw.index(b"stsc")+16):
        no_export(exe,"mp4",raw,"--gap",f"{start}:1")
    no_export(exe,"mp4",raw,"--read",f"1:{len(raw)-1}")
    no_export(exe,"mp4",raw,"--directory","reports")
    no_export(exe,"mp4",raw,"--max-record",len(raw)-1)
    for shift in range(1,8):
        off=(4<<20)-shift
        _,rows,got=trial(exe,bytes(off)+raw+b".",["mp4"],"--gap",f"{off+len(raw)}:1")
        assert len(got)==1 and got[0]["sha256"]==digest(raw)
        assert rows[0]["region"]["offset"]==off and rows[0]["region"]["length"]==len(raw)
    # The last media box can legally continue to EOF in an ordinary
    # file. A carved byte range has no such authority over its suffix.
    tail=items["header-first"]
    opened=change(tail,b"mdat",-4,0)
    incomplete(exe,"mp4",opened+b"suffix",opened)
    for opts in ([],["--allow-partial"]):
        _,rows,got=trial(exe,opened+raw,["mp4"],*opts)
        assert [(x["region"]["offset"],x["grade"]) for x in rows]==[
                (0,"partial"),(len(opened),"structured")]
        assert sorted(x["sha256"] for x in got)==sorted(map(digest,[opened,raw] if opts else [raw]))
    incomplete(exe,"mp4",raw+b"anything",raw,"--max-record",len(raw))
    incomplete(exe,"mp4",raw+b"anything",raw,"--max-record",len(raw)+1)
    gap=raw.index(b"mdat")+8
    for opts in ([],["--allow-partial"]):
        _,rows,got=trial(exe,raw,["mp4"],"--gap",f"{gap}:4",*opts)
        assert len(rows)==1 and rows[0]["grade"]=="partial" and len(got)==(2 if opts else 0)
        if opts:
            assert [(x["logical"]["offset"],x["sha256"]) for x in got]==[
                    (0,digest(raw[:gap])),(gap+4,digest(raw[gap+4:]))]
    assert not trial(exe,raw,["mp4"],"--gap",f"{gap}:4","--allow-partial","--match-sha256",digest(raw))[2]
    altered=edited(raw,gap,b"x")
    _,rows,got=trial(exe,altered,["mp4"])
    assert len(got)==1 and rows[0]["grade"]=="structured" and got[0]["sha256"]==digest(altered)
    no_export(exe,"mp4",altered,"--match-sha256",digest(raw))
    nested=classic([len(raw)],raw=raw)
    _,rows,got=trial(exe,nested,["mp4"])
    assert {x["sha256"] for x in got}=={digest(nested),digest(raw)}
    _,rows,got=trial(exe,nested,["mp4"],"--outer-only")
    assert len(got)==1 and got[0]["sha256"]==digest(nested)
    print("FC04o 7 signature splits, 7 metadata gaps, size-zero media, nested, "
          "allow-partial and exact original checks",flush=True)


if __name__ == "__main__":
    assert __debug__ and os.getuid() != 0 and os.getenv("DRE_REMOTE_LAB") == "1"
    exe = Path(sys.argv[1]).resolve()
    legacy = Path(sys.argv[2]).resolve() if len(sys.argv) == 3 else None
    items = samples()
    score(exe,"mp4",items,dict.fromkeys(items,"structured"),legacy)
    bad(exe, items)
    bounds(exe, items)
    if os.environ.get("DRE_FFMPEG") and os.environ.get("DRE_FFPROBE"):
        refs=independent()
        refs.update(independent(True))
        score(exe,"mp4",refs,dict.fromkeys(refs,"structured"),legacy)
    if worker := os.getenv("DRE_RESTART_TEST"):
        files=[classic([n+61],before=n%2==0) for n in range(70)]
        inner=items["basic"]
        outer=classic([len(inner)],raw=inner)
        # The interrupted batch ends with the outer candidate. Rebuild
        # its media boundary before evaluating the following inner header.
        files[63]=outer
        image=b"".join(files)
        expected=files[:64]+[inner]+files[64:]
        restart(exe, Path(worker), "mp4", expected, image=image, at_checkpoint=64)
