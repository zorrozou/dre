"""CP03b. Judge public acceptance IDs against originals before reporting counts."""
import bz2
import contextlib
import gzip
import io
import json
import os
from pathlib import Path
import re
import sys
from tempfile import TemporaryDirectory
import zlib

from acceptance import digest
from baseline import run_one, store_image
import binary
import lucene

DOCS = Path(__file__).resolve().parents[1] / "docs"
REPORT = DOCS / "verification"
OLD = (
    "2df32164616436ad448b14b684a9d97f06e8830bb0eb4a0b92d66cebb023d38a",
    "20b67a4a911c434e12adc3caeb6693097e91942e97f8aa2bba65cc7c26715015",
    "b5e39bf194641be6286ff68bfeb29d73fcd075556a28cae7fbd5acb77bfef1e5",
)


def register():
    groups, rules = {}, {}
    for row in (DOCS / "ACCEPTANCE.md").read_text().splitlines():
        if not re.match(r"^\| [A-Z]\d+ \|", row):
            continue
        key, title, name, *_ = [c.strip() for c in row.strip("|").split("|")]
        if re.fullmatch(r"S\d\d", key):
            continue
        assert key not in groups and key not in rules, key
        if len(key) == 3:
            groups[key] = title
        else:
            rules[key] = name
    for data, parts, digits in (
        (groups, {"E":7, "X":6, "F":7, "N":4, "B":5}, 2),
        (rules, {"F":69, "T":33, "X":21, "L":123}, 3),
    ):
        assert set(data) == {p + str(i).zfill(digits) for p, n in parts.items() for i in range(1, n+1)}
    return groups, rules


def originals():
    import ararchives
    import containers
    import cpioarchives
    import elfobjects
    import javaclasses
    import lz4frames
    import lzopframes as lzo
    import machobjects
    import pdfdocs
    import peobjects
    import pictures
    import tararchives
    import tiffimages
    import ziparchives
    import zstandard

    sample = b"DRE file boundary sample " * 13
    pic = pictures.pictures(False)
    jpg = pic["jpeg-mono"]
    exif = b"Exif\0\0II*\0\x08\0\0\0" + bytes(6)
    # Make APP1 first. A JFIF file containing a later EXIF tag is still F001.
    app1 = jpg[:2] + pictures.block(0xe1, exif) + pic["jpeg-bare"][2:]
    assert jpg[3] == 0xe0 and app1[3] == 0xe1 and pic["jpeg-bare"][3] not in (0xe0, 0xe1)
    assert pic["gif-87"][:6] == b"GIF87a" and pic["gif-89"][:6] == b"GIF89a"
    fat = machobjects.multi([machobjects.object_file(True, True, 901),
                             machobjects.object_file(True, False, 902)])
    cases = {
        1: ("jpeg", jpg), 2: ("jpeg", app1), 3: ("jpeg", pic["jpeg-bare"]),
        4: ("png", pic["png-idats"]), 5: ("gif", pic["gif-89"]), 6: ("gif", pic["gif-87"]),
        7: ("bmp", binary.bitmap()), 8: ("webp", binary.SMALL[0]),
        9: ("tiff", tiffimages.layout(3)[0]), 10: ("tiff", tiffimages.layout(4, order=">")[0]),
        11: ("pdf", pdfdocs.original()), 12: ("zip", ziparchives.archive([("member", sample, 0)])),
        13: ("elf", elfobjects.obj(True, False)), 14: ("pe", peobjects.sample(True)),
        15: ("class", javaclasses.definition()), 16: ("macho", machobjects.object_file(True, False)),
        17: ("macho", machobjects.object_file(True, True)), 18: ("macho", fat),
        19: ("sqlite", binary.database(4096)), 20: ("wav", binary.pcm(bytes(536))),
        28: ("gzip", gzip.compress(sample, mtime=0)),
        30: ("bzip2", bz2.compress(sample, compresslevel=1)),
        31: ("bzip2", bz2.compress(sample, compresslevel=9)),
        33: ("lz4", lz4frames.BASIC["ordered-116"]), 34: ("zstd", zstandard.basic()["mixed"]),
        41: ("lzop", lzo.header(1) + lzo.block(1, sample) + lzo.word(0)),
        42: ("tar", tararchives.archive([("member", sample)])),
        43: ("7z", containers.seven(sample)),
        44: ("rar", containers.rar5(containers.file5(sample))),
        45: ("rar", containers.rar4(containers.file4(sample))),
        48: ("iso", binary.disc()),
        49: ("ar", ararchives.MAGIC + ararchives.record("member/", sample)),
        65: ("lucene", lucene.make(b"ExampleFormat", 3, sample)),
    }
    for i, level in enumerate([0, 2, 6, 9]):
        stream = zlib.compress(sample, level)
        assert stream[:2] == bytes((120, [1, 94, 156, 218][i]))
        cases[37+i] = ("zlib", stream)
    for i, fmt in enumerate(("bin-le", "newc")):
        cases[46+i] = ("cpio", cpioarchives.rec(fmt, "member", sample) + cpioarchives.end(fmt))
    assert cases[46][1].startswith(bytes.fromhex("c771"))
    return {f"F{i:03}": (driver, bytes(blob)) for i, (driver, blob) in sorted(cases.items())}


def reference(root, image, src, fc, standalone):
    # Compare just complete matches. A prefix or extended export cannot count
    # as the known object. Do not use an old program's label as ground truth.
    path = store_image(root, "reference", image, src)
    modes = {}
    for n in [0, 512, 1024, 2048, 4096, 65536]:
        args = [] if n == 0 else ["--blocksize", str(n), "--min-conf", "0"]
        modes[str(n)] = [fc, "$INPUT", "--recover", "$OUT", "--json", *args]
    if standalone is not None:
        modes["codec"] = [standalone, "--device", "$INPUT", "--out", "$OUT"]
    results = {}
    for mode, cmd in modes.items():
        with contextlib.redirect_stdout(io.StringIO()):
            run = run_one(path, "old-"+mode, cmd, src, lambda _: True)
        assert run["exit"] == 0 and path.read_bytes() == image
        results[mode] = set(run["confirmed"])
    if standalone is not None:
        assert results["codec"] == set(src)
    return results


def compare(exe, cases, fc, standalone=None, ext=None):
    src = {k: b for k, (_, b) in cases.items()}
    assert len(set(map(digest, src.values()))) == len(src)
    rules = sorted({rule for rule, _ in cases.values()})
    result = {k: {} for k in src}
    for layout, aligned in (("sector", True), ("shift", False)):
        with TemporaryDirectory() as name:
            root = Path(name)
            image, offsets = lucene.image_for(src, aligned)
            modes = reference(root, image, src, fc, standalone)
            if ext is not None:
                _, inner, more = lucene.recover(exe, root/"check", src, ext, aligned=aligned)
                assert not inner and not more
                _, inner, more = lucene.recover(exe, root/"corrupt", src, ext, aligned=aligned, damage=True)
                assert not inner and not more
                passed = set(src)
            else:
                _, candidates, receipts = binary.trial(exe, image, rules, "--outer-only")
                by_id = {r["candidate_id"]: r for r in receipts}
                passed = set()
                for c in candidates:
                    if c["id"] not in by_id:
                        continue
                    key = offsets[c["region"]["offset"]]
                    driver, blob = cases[key]
                    assert key not in passed and c["driver"] == driver and c["provenance"] == "unknown", key
                    assert c["region"]["length"] == len(blob) and by_id[c["id"]]["sha256"] == digest(blob), key
                    passed.add(key)
                assert len(passed) == len(receipts)
                # Break the first byte of each proved range. Interior objects
                # may still be found, but no original can now be delivered.
                gaps = [v for pos in offsets for v in ("--gap", f"{pos}:1")]
                _, damaged, kept = binary.trial(exe, image, rules, "--outer-only", *gaps)
                picked = {r["candidate_id"] for r in kept}
                assert not any(c["region"]["offset"] in offsets for c in damaged if c["id"] in picked)
                assert not set(map(digest, src.values())) & {r["sha256"] for r in kept}
                _, _, filtered = binary.trial(exe, image, rules, "--directory", "selected")
                assert not filtered
            prior = set().union(*modes.values())
            assert prior <= passed, ("lost reference originals", sorted(prior - passed))
            assert passed == set(src), ("missing originals", sorted(set(src) - passed))
            for k in passed:
                result[k][layout] = [m for m in modes if k in modes[m]]
            print("CP03b", sorted(src)[0], layout, "DRE", len(passed), "filecarver",
                  len(set().union(*(s for m,s in modes.items() if m != "codec"))),
                  "dedicated", len(modes.get("codec", [])), flush=True)
    return result


def exercise(exe, fc, standalone, oracle):
    groups, rules = register()
    for path, expected in zip([fc, standalone, oracle], OLD, strict=True):
        assert digest(path.read_bytes()) == expected, path.name
    codec = {r["codec"]: r["extension"] for r in json.loads(oracle.read_text())["items"]}
    names = {k: v for k,v in rules.items() if k.startswith("L")}
    assert set(names.values()) == set(codec) and len(codec) == 123 and len(set(codec.values())) == 35
    items = {k: ("lucene", lucene.make(name.encode("ascii"), 3, b"identifier test")) for k,name in names.items()}
    suffix = {k: codec[name] for k,name in names.items()}
    report = compare(exe, originals(), fc)
    report.update(compare(exe, items, fc, standalone, suffix))
    import transloghint
    report.update(transloghint.report(exe, fc))
    import ruleoverlap
    report.update(compare(exe, ruleoverlap.special(exe,fc,oracle), fc))
    import textreference
    report.update(textreference.report(exe, fc))
    import xfscases
    report.update(xfscases.report(exe, fc.parent))
    import innodb
    report.update(xfscases.report(exe, fc.parent, {"X019": ("innodb", innodb.build())}))
    import pgwal
    report.update(xfscases.report(exe, fc.parent, {"X020": ("pgwal", pgwal.segment())}))
    import pgpages
    report.update(xfscases.report(exe, fc.parent, {"X021": ("pgheap", pgpages.page(checks=True))}))
    import rpmpackages
    report.update(xfscases.report(exe, fc.parent, {"X017": ("rpm", rpmpackages.package())}))
    import binlog
    report.update(compare(exe, {"F064": ("binlog", binlog.samples()["CRC32-rotate-1500"])}, fc))
    import ruleoverlap
    report.update(compare(exe, ruleoverlap.positive(fc), fc))
    import mp3frames
    sounds = mp3frames.samples()
    report.update(compare(exe, {"F021": ("mp3", sounds["cbr"]), "F022": ("mp3", sounds["crc"]),
                                "F023": ("mp3", sounds["tag"])}, fc))
    import mp4boxes
    report.update(compare(exe, {"F027": ("mp4", mp4boxes.samples()["basic"])}, fc))
    import matroska
    report.update(compare(exe, {"F026": ("mkv", matroska.samples()["checksum"])}, fc))
    import lzstreams
    compressed = lzstreams.samples()
    report.update(compare(exe, {"F032": ("xz", compressed["xz"]["crc64"]),
                                "F035": ("lzma", compressed["lzma"]["8"]),
                                "F036": ("lzma", compressed["lzma"]["16"])}, fc))
    import flvtags
    report.update(compare(exe, {"F024": ("flv", flvtags.samples()["metadata"])}, fc))
    import oggpages
    report.update(compare(exe, {"F025": ("ogg", oggpages.samples()["interleaved"])}, fc))
    assert set(report) <= rules.keys()
    return report


# Deliberately separate a group with some evidence from full option parity.
# The benchmark rows have no licensed blind-run results.
GROUPS = {
    "E01": ("ET03-open-fragments", "核对间接页及删除名字后的内联、单段、多段和稀疏写入。ET03l、ET03m 各 72 件，ET03n 与 [ET03o](ET03-filled-reservations.md) 各 48 件，[ET03p](ET03-partial-reservation.md) 与 [ET03q](ET03-staged-reservation.md) 各 72 件，均按各自样本交付。[ET03r](ET03-open-leaf.md)和[ET03s](ET03-open-leaves.md)分别增加 15 组单页与多页索引的同卷比较。ET03k 中旧工具命中的一件带撤销记录的原件仍需外部摘要"),
    "E02": ("M3-usage", "对照覆盖、撤销、空提交和保留策略下的同一版本"),
    "E03": ("M3-fast-commit", "外部日志和不同格式的只读回放仍需逐路径比较"),
    "E04": ("M3-prior-orphan", "补齐新旧布局组合、不同占用状态与错误几何"),
    "E05": ("M3-lucene", "编码名实验未覆盖所有树形分片与块长多解"),
    "E06": ("OS02-names", "可选可读名、并发和中断后交付已对照，继续核对旧命名与扫描断点"),
    "E07": ("ET08-raw-linux", "已核对整卷记录、独立记录与手工偏移、按表定位。无卷头时只解释字段。其他创建系统及受损布局仍需逐项对照"),
    "X01": ("XF03-attrleaf", "内置日志、反向映射、扩展属性和符号链接已有分项对照，[多叶属性索引](XF03-attrtree.md)已验证到两层，[属性映射树](XF03-attrbmap.md)已核实交错分配，继续核对外置日志及更多映射层级"),
    "X02": ("XF04-search", "已核空闲区、EOF、共享与反向映射、物理槽及无日志搜索，继续对照多段重叠与复用"),
    "X03": ("XF05-truncate", "普通区、实时区、分次预留和截短后的旧区间已有对照，仍需循环日志与更复杂的分配结构"),
    "X04": ("M3-xfs-truncated", "核对错位、旧卷、实时区与继续读取的退出语义"),
    "X05": ("XF07-final-names", "短目录和单块目录已核对硬链接、同名替换与清空，另核对[两页目录的旧名和解绑](XF07-leaf-history.md)。已核对单层节点下多张叶页的初始历史名称。核实稳定布局内三次后续名称变化，旧名不作授权。另核对[父指针](XF07-parent.md)、[属性树](XF07-parent-trees.md)、[用户值与链接目标](XF07-parent-streams.md)和[区间交换](XF07-exchange.md)的现存对象。更深索引、历史父指针及未完成交换仍需逐项验证"),
    "X06": ("CP02-sparse", "稀疏文件、复制上限和物理槽搜索已有独立对照，继续核实组合选项、并发性能及两套旧入口的差异"),
    "F01": ("CP03-rows", "逐个补正例并验证冲突、伪头、分值和终止条件"),
    "F02": ("M3-boundaries", "[多图索引](FC03-multi-picture.md)已核相邻成员和冲突，[ZIP 本地记录](FC03-zip-entry.md)已核缺目录和成员损坏，[XML 和 JAR](FC03-zip-documents.md)已核内容，继续补其他容器与弱签名的内嵌、损坏和预算样本"),
    "F03": ("FC06-blocks", "33 类文本、日志与旧分块线索已核样本，继续混合语料、阈值和版本测试"),
    "F04": ("FC08-raw", "五档块长和末尾差异有记录，仍需叠加扫描选项"),
    "F05": ("FC09-window", "已核块选择、大小、预估、统计、分页、限时、并发、参考分、输出前缀及两类窗口，继续核对叠加参数和格式变体"),
    "F06": ("ET08-intervals", "连续改名、复用及中间最多 16 笔其他提交已按样本核对。[索引根](ET08-index-root.md)及直接连接多张叶页时的相邻删除已有样本，另核实[空提交及回绕](ET08-index-empty.md)。已补[一级中间页](ET08-index-branches.md)及[读量对照](ET08-index-reads.md)，仍需补更深历史索引及断链"),
    "F07": ("FC07-xfs", "XFS 21 项各有一组对照。仍需多版本、合并冲突及 ext4 逻辑流专用边界"),
    "N01": ("NT03-history", "硬链接、空文件与非驻留前段被占用已共存。[小目录](NT03-resident-index.md)和[大目录](NT03-directory-pages.md)分别补充 16 和 20 条未确认名称。仍需原生 Windows 混合样本"),
    "N02": ("NT03-overlap", "同名重建和再次释放后，[初次筛选](NT03-filtered-overlap.md)仍保留已观察到的重叠。继续核对原生 Windows 和不完整记录"),
    "N03": ("NT04-deleted-mixed", "四种簇大小已核对混合流删除前后、名称失效与属性列表联合缺口。继续补原生 Windows 和其他生成器"),
    "N04": ("NT05-array", "补充[两份精简快照与轮转阵列](IT03-ntfs-thin.md)、[记录位图分段](NT05-record-bitmap.md)、[共享扩展记录](NT05-packed-records.md)和[卷位图分段](NT05-volume-bitmap.md)。仍需原生 Windows 对照及自然分段现场卷"),
    **{f"B0{i}": ("", "两款商业工具均待独立盲评") for i in (1, 2, 4, 5)},
    "B03": ("FC05-rules", "已验证模板和逻辑流，仍需两款商业工具独立盲评"),
}
MODES = ["0", "512", "1024", "2048", "4096", "65536", "codec"]
ROWS = REPORT / "CP03-rows.md"


def symbols(key):
    if key.startswith("T"):
        return ["auto",*MODES[1:-1]],"0ABCDE"
    if key=="F063":
        return MODES[:-1],"0ABCDE"
    if key.startswith("X"):
        return ["xfs-c","xfs-go"],"XG"
    return MODES,"0ABCDEL"



def pending(key):
    if key.startswith("T"):
        return "文本规则待对照"
    if key.startswith("X"):
        return "XFS 专项待对照"
    if key == "F029":
        return "已核 256 种方法值，仅与 F028 重合"
    if "F050" <= key <= "F062":
        return "对应扩展名已核，旧专用标签待证"
    return "未运行"


def render(report):
    groups, rules = register()
    assert groups.keys() == GROUPS.keys() and report.keys() <= rules.keys()
    out = [
        "# CP03b　功能与规则逐项记录", "",
        "[判定方法与限制](CP03-matrix.md) · [首版验收条件](../ACCEPTANCE.md)", "",
        "## 功能组", "",
        "链接仅代表相关样本。各组尚需完成最后一列的对照。", "",
        "| 组 | 目标 | 已有记录 | 待完成的对照 |",
        "| --- | --- | --- | --- |",
    ]
    for key, title in groups.items():
        doc, todo = GROUPS[key]
        if doc:
            assert doc == "CP03-rows" or (REPORT / (doc+".md")).is_file(), doc
        link = "[下表](#规则)" if doc == "CP03-rows" else f"[部分样本]({doc}.md)" if doc else "未单独核对"
        out.append(f"| {key} | {title} | {link} | {todo} |")
    out += [
        "", "## 规则", "",
        "两列旧结果按原件长度和摘要判断。0 是默认配置，A 到 E 是 512、1024、2048、4096、65536 字节档，"
        "L 是原有 Lucene 专用程序。X 编号单独用 X、G 表示旧 XFS C 版和 Go 版。短横线表示运行后没有同长同摘要的产物，空白表示未比较。", "",
        "T 编号只判文本片段。两列分别是密集组及首段前放 73 个空格的错位组。旧工具另开文本开关，"
        "任一例原样交付即记录该模式，标签和短例见[文本对照](FC06-text.md)。DRE 需两例及短例均通过。", "",
        "F063 的 [分块线索](FC06-hint.md)仅按片段计，签名无法证明日志有效。"
        "[官方日志核对](FC06-translog.md)另验，不能重复计数。", "",
        "| 编号 | 登记名称 | DRE 两种布局 | 旧结果对齐 | 旧结果错位 |",
        "| --- | --- | --- | --- | --- |",
    ]
    for key, name in rules.items():
        status, first, second = pending(key), "", ""
        if key in report:
            case = report[key]
            assert set(case) == {"sector", "shift"}
            def encode(layout):
                modes = case[layout]
                choices,letters = symbols(key)
                assert modes == [m for m in choices if m in modes]
                assert ("codec" in modes) == key.startswith("L")
                return "".join(letters[choices.index(m)] for m in modes) or "-"
            first, second = encode("sector"), encode("shift")
            status = {"L":"封装样本通过","T":"片段样本通过"}.get(key[0],"正例通过")
            if key=="F063":
                status="线索片段通过"
        out.append(f"| {key} | {name} | {status} | {first} | {second} |")
    return "\n".join(out) + "\n"


def recorded():
    rows = {}
    for line in ROWS.read_text().splitlines():
        if not re.match(r"^\| [FTLX]\d{3} \|", line):
            continue
        key, _, status, a, b = [p.strip() for p in line.strip("|").split("|")]
        if status not in ("正例通过", "封装样本通过", "片段样本通过", "线索片段通过"):
            continue
        def decode(value):
            choices,letters = symbols(key)
            return [] if value == "-" else [choices[letters.index(c)] for c in value]
        assert key not in rows
        rows[key] = {"sector": decode(a), "shift": decode(b)}
    assert render(rows) == ROWS.read_text(), "Stale or incomplete CP03b table"
    return rows


if __name__ == "__main__":
    assert __debug__ and os.getenv("DRE_REMOTE_LAB") == "1" and os.getuid() != 0
    if len(sys.argv) == 1:
        rows = recorded()
        assert digest(json.dumps(rows, sort_keys=True, separators=(",", ":")).encode()) == (
            "ea4cc73ae9d8302c0ae911ad184e97c4daff6784cbbc3d14a25aa31a5d8e856e")
        print("CP03b register 29 groups 246 rules, recorded", len(rows))
    else:
        assert len(sys.argv) in (5, 6)
        report = exercise(*(Path(p).resolve() for p in sys.argv[1:5]))
        if len(sys.argv) == 6:
            with Path(sys.argv[5]).open("x") as out:
                out.write(render(report))
        else:
            assert report == recorded(), "Unexpected reference delta"
