# FS03c.2 · 按 F2FS 检查点还原文件

[实现 9882c3e](https://github.com/zorrozou/dre/commit/9882c3e)　[f2fs/1](../../internal/fs/f2fs)　[造样脚本](../../test/create-f2fs.sh)　[独立原件和损坏试验](../../test/f2fs.py)

这个驱动可以从受支持的单成员 F2FS 镜像中提取正常卸载后可达的常规文件。计划参数为 `--driver f2fs --include-live`。只看元数据可再用 `--list-only`。文件键中的 `snapshot` 是 `cp-` 加实际检查点版本号的十六进制表示，表明本次选择的位置，不代表对外提供历史快照查询。

## 怎样排除旧地址

1. 从 1024 和 5120 字节位置检查两个超级块。验证块和段几何、区域次序、卷身份与可选超级块 CRC。两份合法几何冲突时停止。支持的块大小是 4096 字节，每段 512 块。
2. 检查两个包的边界、头部 CRC、首末页相等性，再按 64 位回卷序号计算相对次序。差值正好为半个序号空间时无法排序。损坏导致连代次也无法确认的包不参与排序，报告替代包缺失。能识别代次的未正常卸载或不支持的包构成屏障。使用 [history.Select](../CHECKPOINTS.md) 拒绝同代有效内容分歧，比较内容时连同摘要页计算指纹。指纹用于识别一致性，不声称这些摘要有盘上数据校验码。
3. [cluster.PairTable](../../pkg/cluster/pair.go) 读取该检查点内的版本位图。节点地址表 NAT 每 512 页分组交错，段信息表 SIT 按整个表长分组。当前页不可读时，另一个版本不能当作镜像。先用同包日志替代对应的 NAT 和 SIT 记录，核对 SIT 有效位数、全卷有效块数、节点块数。当前段用检查点摘要，其他段用 SSA 中对应的摘要。
4. 核对节点 ID、所属 inode、节点层次位置和可选 inode 校验。按占用位读取内联目录和块目录，核实 `.`、`..`、跨槽文件名、硬链接、节点类型与链接数。目录记录的位序与版本位图不同。正文可来自内联区、inode 直接地址、两级间接树等。每个外部数据块分别核对段有效性和摘要中的节点号、版本及槽号。元数据缺失不能解释为零。区分格式定义的空洞、缺失地址与不完整的树。
5. 统一使用只读视图、候选、权限和交付。某数据块的归属不符只影响其覆盖范围。`mapped` 表示映射通过本驱动检查，不能替代与原件逐字节核对。

格式参考见 [Linux F2FS 文档](https://docs.kernel.org/filesystems/f2fs.html)、[磁盘字段](https://github.com/torvalds/linux/blob/master/include/linux/f2fs_fs.h)、[检查点](https://github.com/torvalds/linux/blob/master/fs/f2fs/checkpoint.c)、[段信息](https://github.com/torvalds/linux/blob/master/fs/f2fs/segment.c)、[节点](https://github.com/torvalds/linux/blob/master/fs/f2fs/node.c)和 [inode 校验](https://github.com/torvalds/linux/blob/master/fs/f2fs/inode.c)。

## 远端实测

在指定的隔离 Linux amd64 环境使用 f2fs-tools 1.16.0。造样仅在私有挂载命名空间内操作新建的 128 MiB 临时普通文件。先创建、同步、改写和删除，再同步、正常卸载并做 `fsck.f2fs --dry-run`。DRE 以普通用户读取未挂载的只读副本。输入、工作区和交付目录独立。

| 组别 | 独立验收 |
| --- | --- |
| 默认布局、启用 extra_attr、inode_checksum、sb_checksum 和 flexible_inline_xattr 的布局 | 两份镜像各 36 个常规文件，37 条路径，17084664 字节逐一相等。硬链接只交付一次，空文件保留。含 12940079 字节大文件、内联、带空洞、跨槽 Unicode 名和改写后的内容。删除项和符号链接没有作为存活常规文件交付 |
| 深层稀疏文件 | 逻辑长 9663676673 字节。在 0、5 MiB、6 GiB、9 GiB 各实写 257 字节。清单模式核对所有区间连续，只有这四块指向数据。按报告物理位置读取核对四处原件，交付为零。未进行 9 GiB 全量文件导出 |
| `sload.f2fs` | 此版工具产生过两个同代包，inode 数分别是 3、1。只有 3 与段表一致，保留两件，报告不完整。损坏这份后不会根据另一份错误计数出件 |
| 位图、日志和校验 | 非活动 NAT 页缺 1 字节无影响，活动页相同缺口阻止对应目录读取。改写后的节点取自 NAT 日志。首份超级块 CRC 错误可用第二份，两份都坏无匹配。改写文件的 inode 校验失败只保留另 35 件 |
| 缺段和冲突 | 当前段摘要和独立 SSA 分别破坏一条。两次各隔离对应的 4096 字节。数据第 13 字节起缺 73 字节，剩余区间均按原位置相等。包尾损坏只读另一个可核实代次并明确标注。重算 CRC 后同代冲突、较新脏包、同代脏包都无交付 |
| 单元和随机输入 | 64 位回卷、半区间、普通和压缩布局的摘要页边界、槽位、取消、空洞证据与预算。目录解码运行 500000 次模糊测试。成对表覆盖两种位序及 8 种分组 |

仅在指定测试环境复现，需已有内核 F2FS 支持、造样工具与私有命名空间权限。以下命令不接收真实设备。

```sh
export DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 PYTHONDONTWRITEBYTECODE=1
CGO_ENABLED=0 go build -trimpath -o dre ./cmd/dre
python3 test/f2fs.py ./dre
go test ./internal/fs/f2fs ./pkg/cluster
go test -fuzz '^FuzzDirectory$' -fuzztime=500000x -parallel=6 ./internal/fs/f2fs
```

Linux amd64 目标的可重复构建 SHA-256 为 `7f492387f960058e72e898127f8d6af61a75ebe124bc5a6763911e3ffb446840`。其他构建目标仅交叉编译。

## 还缺什么

本轮未追踪已删除文件、非正常关机后的写入、孤儿处理、较早检查点浏览、多成员、加密、文件压缩、大小写折叠、扩展检查点载荷和大 NAT 位图。未验证手机实盘、长期碎片化、超大卷与不同厂商实现。驱动对段数、目录总量、链接、单文件分段及节点数设限。归属检查不等于对文件正文提供端到端校验。新格式不能仅凭成对选页接口宣称兼容。
