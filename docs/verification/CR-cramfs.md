# CR01　CramFS 作为单成员驱动接入

[方法矩阵](../FILESYSTEMS.md) · [接入指南](../DRIVER_GUIDE.md) · [独立判据](../../test/cramfs.py)

在一个只读来源上执行 `dre plan --source image --driver cramfs --include-live --work work --output out`。准备独立输出目录，查看计划后按[通用授权步骤](../../README.md)执行。`cramfs/1` 提取 FSID v2 镜像内可达的普通文件，保留空文件和原始名字。不会跟随符号链接、打开设备或寻找已释放的文件。读取端只依赖 Go 标准库和 DRE 现有模块。

## 驱动和通用代码的分工

1. [卷头](../../internal/fs/cramfs/disk.go)在 0 和 512 处检查魔数、签名、长度、字节序和根目录位置。两个合理的头不自动择一。用 [IndexCRC32](../CRC.md) 计算两个区间，中间接四个零。覆盖超级块到声明的卷尾，排除前置启动区，保留末尾填充。镜像 CRC32 不匹配时不能判断改动的是数据还是名字，整卷停止交付。已知有缺失区间时报告未验证，仍可在全部结构可读并一致的情况下交付可读范围。不能把 CRC 当作真实性证明。
2. [目录](../../internal/fs/cramfs/tree.go)按字节序拆解位域，`WalkGuard` 限制重复目录，`names.Path` 记录原始名字。文件以目录项位置区分。两个同长文件指向同一个页表时可共享映射，仍是两个独立对象。不同尺寸引用同一页表或目录、页表、载荷互相重叠时停止。物理占用交给 [FindOverlaps](../../pkg/usage/overlap.go) 核对。
3. 盘面没有页长字段。汇总非空文件与符号链接的独立页表，从 512 到 65536 的二次幂中检查镜像对齐和总页数。每张表按文件长度向上取整。页长加倍时每个计数都不会增大，任一多页文件的计数必然减小。因此多个页长都成立时，每份非空内容只能有一页。证据保留歧义，不报告确定页长，拒绝依赖页长解释的明文直接指针。
4. [映射](../../internal/fs/cramfs/pages.go)将普通页尾、直接指针、两字节压缩长度、明文页和显式空洞转换成 `Data`、`Zero` 或 `Decoded`。只有开启空洞标志时相等的普通页尾才生成零。直接指针按四字节单位换算，后一页从实际末端取值。交给 [Unit](../UNITS.md) 的 zlib 页必须独立解出规定长度。拒绝完整对齐末页的明文直接指针，避免不同读者对尾长的解释不一致。
5. [注册](../../pkg/dre/engine.go)和能力声明以外，无需改作业调度、输出授权、目录选择、索引或编解码器。单次打开最多 288 MiB 镜像、65536 条记录、262144 页，重复文件名各自映射也计入页预算，路径代价上限 32 MiB。整卷校验会在重新打开时重读，读取预算应覆盖这些消耗。

## 指定 Linux 测试机的验收

| 样本 | 结果 |
| --- | --- |
| util-linux 2.41.3 生成八种页长、两种字节序、四组参数 | 64 份镜像，每份 7 件，累计 10460992 字节。逐件与写入前原件比对，另用 Python zlib 检查 576 个不同物理位置的流 |
| 普通、带 512 字节启动区 | 32 份另用 `fsck.cramfs --extract` 与原件比对。修改启动区不影响卷内校验 |
| 显式空洞、启动区加移位根和空洞 | 本机所用版本的 `fsck.cramfs` 报不支持这些特性。其余 32 份由 `mkfs.cramfs` 写入，核对已知原件和独立解码 |
| [手工构造的扩展指针](../../test/cramfs.py) | 大小端各一份，明文、压缩、直接和普通交替。更改指针、表位置、计数或标志并重新计算正确的 CRC，26 份反例全部无交付。扩展指针尚缺独立写入工具的真实样本 |
| 两个同内容文件共享一页 | 一字节缺失和重新计算卷校验后的 zlib 损坏各测一次。两个文件各少 4096 字节，核对所有交付区间。单纯修改载荷不重算卷校验时整卷未交付 |
| 其他输入和恢复流程 | 三成员条带、空目录、空文件、页长歧义、252 字节名、目录过滤和五处进程退出后的索引恢复通过。另测 12 个重算校验的目录错误，竞态检查和 25 万次页指针随机输入 |

使用测试机上的 `mkfs.cramfs` 和 `fsck.cramfs`。`scripts/verify-filesystems.sh` 调用全套 Python 用例。只运行该格式时，设置 `DRE_REMOTE_LAB=1`，将 CLI 和 `go test -c ./pkg/dre` 的测试二进制分别放在临时目录。以 `DRE_RESTART_TEST=/path/to/test-binary python3 test/cramfs.py /path/to/dre` 运行。运行 `go test -race ./internal/fs/cramfs` 和 `go test -run '^$' -fuzz '^FuzzTable$' -parallel=4 -fuzztime=250000x ./internal/fs/cramfs` 复核单元测试和随机输入。

格式参考 [Linux CramFS 文档](https://www.kernel.org/doc/html/latest/filesystems/cramfs.html)、[卷头和指针定义](https://github.com/torvalds/linux/blob/master/include/uapi/linux/cramfs_fs.h)、[内核页读取](https://github.com/torvalds/linux/blob/master/fs/cramfs/inode.c) 与 [util-linux 写入格式](https://github.com/util-linux/util-linux/blob/master/disk-utils/mkfs.cramfs.c)。非 4 KiB 样本验证离线恢复，未验证在当前内核上能挂载。
