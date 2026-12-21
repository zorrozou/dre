# XFS 单卷与共享区间验证

2026-12-21　XF01、XF02、QA03 的首批实测。代码 `9b2a70b`，源树 `ff0687dcc253de7ed25b3f1d2b3ef15c5f211ba9`。本轮只选择 `--driver xfs`，没有借助雕刻器认领文件。

## 如何判断可交付

- 先读 v5 超级块、分配组、inode 索引与空闲区间树。检查元数据 CRC32C、地址、组号、身份和记录数。编码块号需要先拆出分配组与相对块。镜像偏移最后由只读视图换算。
- 从最近的干净卸载沿内部日志逆向读取。核对记录校验、周期、前一记录位置、事务开始与提交、inode 所在地址、历史代次、创建时间和最终释放记录。只采纳同一条证据链中的历史映射。仅在有链接的历史记录也能证明长度为零时认定空文件。
- 当前 inode 已空闲仍需分段检查当前块占用。与恢复目标冲突的区间记为缺失。显式空洞与未写范围根据文件语义为零。两种情况分开记账。关闭部分交付时保留缺段候选。
- 已分配目录中的有效路径可用于当前版本。旧日志内的名称有对应代次线索，但不足以证明当时完整祖先链。目录限定下不凭这些名字交付旧文件。交付摘要只证明导出的字节能复读。空闲空间不能证明其历史内容从未被改写。

## 可复现样本与结果

[生成脚本](../../test/create-kernel-image.sh) 在远端 Linux 私有挂载命名空间新建 384 MiB 普通文件，4 个分配组，4 KiB 块，CRC 与 reflink 开启。使用内核写入、同步、改名、链接和删除，卸载后由普通用户运行 DRE。用 `xfs_db -r` 与 `xfs_logprint` 分别核对盘面和日志。独立的 [Python 验收](../../test/xfs.py) 按原始字节、回执逻辑范围和实际交付逐一比较。

| 实验 | 实测结果 |
| --- | --- |
| 普通误删、空文件、短文件 | 131083、0、3 字节逐一相符。131083 字节原件记录初名、改名和别名，只交付一次 |
| 3 MiB 文件的中间 1 MiB 被现存克隆引用 | 默认没有该文件的交付回执。允许部分恢复时只交付偏移 0 和 2097152 的两个 1048576 字节片段。中间明确记录为缺口，任务为部分完成 |
| 目录约束与现存文件 | 加 `--include-live --directory project --allow-partial` 后只有 4 字节现存件和 1 MiB 现存克隆。历史别名不能突破目录限定 |
| 镜像前置 137 字节 | 同一对象 ID、原件和交付结论。内容证据的源地址平移 137 字节 |
| 分别破坏日志、空闲区间组头、超级块校验 | 日志损坏仍可恢复现存件，无历史件。分配状态不可用只交付有独立证据的空文件。超级块损坏零交付 |
| 现存稀疏件，短目录、单块和多块目录 | 41 个数据区间、40 个零区间共 331776 字节。BMBT 映射与原件一致，172 条可证实的链接只交付一次 |
| 共享读取层 | 连续的 16 个 64 KiB 逻辑缺口合并为一段。原因、来源、物理地址不连续时保持边界 |

额外在试验镜像上每次只取一个对象，反复重开驱动并按游标续扫，未重复。`FuzzMetadata` 在 18 秒、6 个工作线程中执行 4812866 次，未发现失败输入。变异主要覆盖目录、inode、extent 和日志解码的局部输入，不构成对损坏卷恢复率的度量。

## 复现与限制

仅在授权测试机上从仓库根目录执行。需 Go、Python、xfsprogs 及与其他文件系统试验对应的工具。挂载仅供隔离造样，不能传入外部设备或现有用户镜像。

```sh
DRE_REMOTE_LAB=1 scripts/verify.sh
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 scripts/verify-filesystems.sh
go test ./internal/fs/xfs -run='^$' -fuzz=FuzzMetadata -fuzztime=18s -parallel=6
```

实测环境 Linux amd64、Go 1.26.8、xfsprogs 6.18.0。另测竞态、独立扩展模块、两套 Lucene 样本、gzip、ext 与 NTFS 回归。Linux arm64、macOS arm64/amd64、Windows amd64 仅交叉编译通过。

当前仅处理有界单卷、v5、内部日志、Linux 小端格式的完整单记录事务及其可核验历史。日志扫描上限 512 MiB，仅处理 32 KiB 日志缓冲格式。删除后需要外部 BMBT 节点、跨记录或跨环日志、复杂共享归属、V4、外部日志、实时区、完整目录历史和重格式化均待后续验证。没有完成历史工具和商业产品对照。

参考 [分配组](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/allocation_groups.asciidoc)、[inode](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/ondisk_inode.asciidoc)、[数据映射](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/data_extents.asciidoc)、[目录](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/directories.asciidoc) 与 [Linux XFS 日志布局](https://github.com/torvalds/linux/blob/master/fs/xfs/libxfs/xfs_log_format.h)。
