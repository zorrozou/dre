# SQ01 / SQ02 / SQ03 · SquashFS 4.0 只读恢复实验

在已有可读镜像上定位常规文件，核对目录、明文与压缩数据。按[Linux 的格式说明](https://docs.kernel.org/filesystems/squashfs.html)、[结构定义](https://github.com/torvalds/linux/blob/master/fs/squashfs/squashfs_fs.h)、[文件块读取](https://github.com/torvalds/linux/blob/master/fs/squashfs/file.c)和[尾片表](https://github.com/torvalds/linux/blob/master/fs/squashfs/fragment.c)实现。最初接收小端 4.0 的 gzip、LZ4 和 LZO 压缩类型，块大小 4 KiB 到 1 MiB。运行时无挂载、外部程序或原生库依赖。

## 调用

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" --driver squashfs --include-live > "$PLAN"
dre run --plan "$PLAN" --approve "$PLAN_ID"
dre query --work "$WORK" --job "$PLAN_ID" --tree
```

`WORK` 与 `OUT` 为已分配的私有目录。批准的 ID 取自计划文件，按已有授权执行。只看目录时用 `--list-only` 并省去输出目录。普通文件在当前目录可达，必须明确选择 `--include-live`。仅当允许分片交付才加 `--allow-partial`，此时按每条回执的逻辑起点读取。恢复结果一律另存。

## 分层约束

1. [驱动](../../internal/fs/squashfs/driver.go)核对超级块、根引用、表界、压缩器和格式选项。超级块摘要用于卷标签。它既不保证正文正确，也不能代替作业的源文件指纹。索引重用仍校验完整镜像。
2. [元数据](../../internal/fs/squashfs/metadata.go)从尾部索引反推表范围，再按块头顺序验证 inode 和目录页的可引用位置。混合表逐页决定明文或 [PageReader](../UNITS.md)。跨页读保留偏移，按最后一页实际解码长度结束，禁止把页内字节当成下一页头。ID 只查范围，不还原属主。
3. [目录](../../internal/fs/squashfs/tree.go)区分基本与扩展 inode。验证目录项顺序、父目录、类型、编号，有导出表时再核对引用。硬链接同对象多路径，循环或同号冲突不能作为可信目录交付。符号链接与设备节点不跟随。路径使用[名字接口](../NAMES.md)。
4. [正文](../../internal/fs/squashfs/file.go)按四字节块长项前进，独立表达空洞、明文、zlib、LZ4 和 LZO。记录尾片物理来源、解码长度下界和起点，交给引擎重新解码、切片、导出、复验。表页正常时只读清单不解码正文。没有根据共享片段推断文件所有权。

每张表上限 65536 页，单次驱动打开最多尝试 65536 次元数据解码，累计预留 512 MiB，缓存保留 16 MiB。目录深度上限 256，目录项总计不超过 131072。每文件最多 32768 个区间。超出资源限额可能中止作业，仍受引擎候选数、作业存储和单文件解码上限约束。未声称可处理任意规模的系统镜像。

## 独立验证

指定的远端 Linux amd64。造样使用 squashfs-tools 4.7.5。先保留原件，再用 `mksquashfs` 写新普通文件，`unsquashfs` 解到另一临时目录验证所有原件和别名。DRE 只读取镜像，按候选 ID、回执偏移和内容与原件核对。[用例](../../test/squashfs.py)包含拒绝错误授权、重放、清单和对象筛选。

| 样本 | 实测结果 | 可复查的边界 |
| --- | --- | --- |
| 合并尾部、明文且无导出表、无尾片、自定义压缩参数、1 MiB 块 | 每组 5 对象、6 路径、17553 字节与原件一致 | 中文、硬链接、空文件、稀疏、不可压缩块、子目录限制。未选存活文件不交付 |
| 522 个文件、522 个尾片块，目录、inode、长度项和片段表均跨页 | 清单 522 件全量核对名字和长度，选取三件共 8446868 字节逐字节一致 | 大文件含 2062 段。只对 3 件测了 DRE 正文导出 |
| 两个小文件共用一个单元，大文件的末尾使用另一单元 | 对各单元分别改字节、丢失一个输入字节，核对所有仍可读内容和每段位置 | 损坏小文件的单元时大文件完整。损坏大文件的尾片时前 12288 字节逐段可交付，末 316 字节缺失 |
| 尾片记录页缺字节、根和目录受损、索引缺口、实际 XZ 镜像 | 尾片不可读时保留经核验的非尾片部分。根及顶层索引样本没有交付。XZ 报不支持 | 不从缺口臆造零字节，明文无校验和时不能识别所有位翻转 |
| [构造小镜像](../../internal/fs/squashfs/driver_test.go) | 表容量、记录边界、起点、身份、取消和续跑，另跑 600000 次模糊输入 | 发现损坏的 inode 总数能超过明文表最大容量，已增加上界检查 |

最初的故障试验把大文件尾和小文件放在同一块作为预期。造样器实际分开存放。改为读取真实来源、按依赖关系逐块制造故障，验证受影响和不受影响的内容。

`DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 已包含实验。此次不验证已删除文件、目录残片推断、旧版 SquashFS、其他压缩器、扩展属性恢复及 Windows 或 macOS 原生运行。文件能完整读取时结果仍为 `mapped`，未由文件系统证明原始内容未变。

[代码 67a2f94](https://github.com/zorrozou/dre/commit/67a2f94)。两次 Linux amd64 构建 SHA-256 同为 `cb3f5c9cc26a143c0667c09cd1a1160ea9f42f158b244077503fb8ddb62414fd`。十项驱动声明与三十三组输入已同二进制交叉核对。

## FS07e.1 / SQ02 · LZ4 与版本 2 驱动

[通用解码器](../../internal/content/lz4.go)读取一个独立的 [LZ4 裸块](https://github.com/lz4/lz4/blob/dev/doc/lz4_Block_format.md)，限制输入和输出各 1 MiB。检查序列边界、历史距离、重复引用、长度扩展和结尾，可在取消时中止。未实现外部字典或 LZ4 帧。按[Linux 读取器](https://github.com/torvalds/linux/blob/master/fs/squashfs/lz4_wrapper.c)核对版本。本次限定压缩器编号 5、明文的 8 字节选项、版本 1、普通或高压缩编码标志。正文、片段和元数据复用同一份代码。驱动版本从 1 升至 2，旧索引应重新生成。

指定远端的 `mksquashfs` 及 `unsquashfs` 4.7.5 对照了 5 组 LZ4 镜像，每组 5 个对象、6 条路径、17553 字节。跨页大样本有 522 个文件、522 个尾片块和 2062 段的大文件，3 个选定对象共 8446868 字节逐字节一致。原有 5 组 gzip 及其大样本同时复核。另测共享片段、单个物理字节缺失、非法引用和 9 类异常选项。高压缩标志的两种合法取值不影响正文。

**可解码不等于原件未变。** 把首个压缩块的第一个字面量从 `0x61` 改成 `0x60`，历史引用使 4091 字节一起变化，最后 5 字节为独立字面量，保持原值。裸块仍然有效，结果为 `mapped`。提供原件 `--match-sha256` 后，原件可交付，变更版本没有交付。误写偏移为零则整个单元不可读，其余区间仍可分片。

- [独立造样](../../test/lz4.py)在 `DRE_REMOTE_LAB=1 DRE_FLASH=1 scripts/verify-filesystems.sh` 中调用测试机的 liblz4 1.10.0。普通与高压缩两组共 2086 个块、35301484 字节逐字节核对，每组解压上限少 1 字节时均失败。DRE 代码无这项依赖。
- 100 万次随机输入与独立的逐字节重复展开模型核对，32 轮竞态。另有[分散输入示例](../../examples/units/lz4_test.go)验证前置填充、压缩数据、缺口、逻辑切片和缓存隔离，作为 [EROFS](https://docs.kernel.org/filesystems/erofs.html) 的接入准备。

## SQ03 · LZO 与版本 3 驱动

`squashfs/3` 在驱动层校验压缩器编号 3 与[官方工具的选项结构](https://github.com/plougher/squashfs-tools/blob/master/squashfs-tools/lzo_wrapper.c)。省略选项时采用默认值。提供选项时只接受明文的 8 字节记录。四种快速编码器的级别字段须为零，LZO1X-999 接受 1 至 9。元数据页、正文和共享尾片全部走公共 [LZO1X 接口](../UNITS.md)，无需专用解码器。升级后请重建计划和索引。

在指定服务器使用 `mksquashfs` 和 `unsquashfs` 4.7.5，按[造样与对照脚本](../../test/squashfs.py)逐个核对结果。

- 17 组镜像覆盖默认参数、4 种快速算法、9 个 999 级别、明文表和数据、禁用尾片、1 MiB 块。每组 5 件 6 路径，17553 字节。与 [5dcfb18](https://github.com/zorrozou/dre/commit/5dcfb183def6386fcc010218e39ae56a15ddfc36) 对照，同一份默认参数镜像从不支持变为 5 件均完整。设置 `DRE_BEFORE_LZO` 为该版本程序路径可复测。
- 大目录核对 522 个对象、522 个尾片块和单个大文件的 2062 段映射。按对象选择 3 件，8446868 字节全部吻合。原 gzip 与 LZ4 的两套跨页样本也通过。
- 19 组编解码选项异常或缺字节、4 处关键表格缺口、共享块的非法结束标志与缺字节。逐项核对依赖受损块的内容和不受影响的文件。修改一个字面量仍可解码为不同内容，`mapped` 不能代替原件校验。指定正确摘要后拒绝变化的文件。
- [重启程序](../../test/restart.py)在 5 处退出，从同一作业继续时索引标识稳定。按索引选择共享尾片中的中文文件，原件摘要和内容匹配。执行 `DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 时包含这些检查。

仅限离线可达对象。镜像自身缺少逐文件内容摘要时，不能自动发现所有仍可解码的错误。

## SQ04 · Zstandard 与版本 4 驱动

`squashfs/4` 识别编号 6。按 [squashfs-tools](https://github.com/plougher/squashfs-tools/blob/master/squashfs-tools/zstd_wrapper.c) 读取可省略的压缩选项。指定时必须是 4 字节未压缩小端有符号数。本次以 4.7.5 的取值验证，只允许 -131072 至 -1 和 1 至 22，省略时默认 15。选项参与卷身份。按[内核窗口设置](https://github.com/torvalds/linux/blob/master/fs/squashfs/zstd_wrapper.c)取数据块长与 8192 字节两者中的较大值。目录等元数据、普通内容和共享尾片均使用[公共单帧接口](../UNITS.md)。旧计划及索引需重建。

[指定服务器验证](../../test/squashfs.py)使用 mksquashfs 和 unsquashfs 4.7.5、libzstd 1.5.7 和独立原件。可用 `DRE_BEFORE_ZSTD=/path/to/97e1f7a/dre` 复测相同默认镜像的接入前结果。

- 原来报告不支持。接入后 31 组各 5 件 6 条路径共 17553 字节。覆盖默认、3 个负值、全部 22 个正值、明文表和数据、无尾片、8 KiB、128 KiB 和 1 MiB 数据块。另有一个实际展开 1 MiB 的多块单帧，末字节缺失后只能交付其后的 2084 字节。展开预算不足时不交付整个文件。
- [跨页目录](../../test/squashfs.py)核对 522 个对象、522 个尾片块、一份含 2062 段的大文件。三件按对象选取的文件共 8446868 字节，与原件一致。五个阶段中断后恢复、重开索引并按摘要选择中文文件均通过。
- 11 种错误或缺失选项、4 处元数据缺口。对各内容块分别改坏魔数或缺读一个字节，逐文件统计缺失范围和可用字节。两个小文件共用一个尾片块，块坏后分别缺 573 和 280 字节。其他块的正文仍与原件一致。
- 另将无帧校验和数据块的一个字面量改为其他值，独立库确认流仍可解码。映射等级仍是 `mapped`。提供原件 `--match-sha256` 后正确版本交付，变化版本不交付。目录可达和语法正确不能证明压缩内容未经历损坏。

运行 `DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 即包含以上样本。在版本 4 中，XZ、LZMA、删除对象和未知选项未开放。

## SQ05 · XZ 与版本 5 驱动

[独立记录](SQ-xz.md)说明 XZ 压缩页、共享尾片、字典和文件数据块的适用范围。独立的 LZMA 压缩类型及已删除对象仍未支持。请重建旧版计划和索引。
