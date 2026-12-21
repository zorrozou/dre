# SQ01 · SquashFS 4.0 只读恢复实验

在已有可读镜像上定位常规文件，核对目录、明文与压缩数据。按[Linux 的格式说明](https://docs.kernel.org/filesystems/squashfs.html)、[结构定义](https://github.com/torvalds/linux/blob/master/fs/squashfs/squashfs_fs.h)、[文件块读取](https://github.com/torvalds/linux/blob/master/fs/squashfs/file.c)和[尾片表](https://github.com/torvalds/linux/blob/master/fs/squashfs/fragment.c)实现。当前只接收小端 4.0 的 gzip 压缩类型，块大小 4 KiB 到 1 MiB。运行时无挂载、外部程序或原生库依赖。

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
4. [正文](../../internal/fs/squashfs/file.go)按四字节块长项前进，独立表达空洞、明文和 zlib。记录尾片物理来源、解码长度下界和起点，交给引擎重新解码、切片、导出、复验。表页正常时只读清单不解码正文。没有根据共享片段推断文件所有权。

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
