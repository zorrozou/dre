# XFS 外部设备和删除证据

## 外部日志

XF06a、XF07b、FS03e.3a、FS03f、S28 日志分支。2026-12-21，`b2efc71`，测试树 `75342869069796f7f796925c139f69bd1e0aa0b2`。接在 [v5 内部日志](M2-xfs.md) 之后。驱动 `xfs/4` 继续使用同一份只读视图。引擎运行时没有挂载或回放。

给 `dre plan --storage storage.json --driver xfs --work work --output out` 的示例。物理输入可以是普通文件，或[已经约束的不同 LV](../STORAGE.md)。工作、输出目录各自独立。

```json
{
  "members": [
    {"id":"main","path":"image"},
    {"id":"journal","role":"xfs-log","path":"log"}
  ],
  "views":[],
  "target":"main",
  "attachments":[{"id":"wal","role":"xfs-log","view":"journal"}]
}
```

缺失的日志可省略，或用 `{"id":"journal","role":"xfs-log","missing_bytes":134217728}` 声明本例的缺失成员。会返回缺失说明。即使在数据盘的相同偏移能读到其他字节也不得用于补日志。单独查询空间占用时只接受主卷。选 `--include-live` 可能读到尚未同步删除的在盘文件，无法核清日志时保留说明和未证明的名字。恢复历史名不能扩大目录授权。

| 先核对的事项 | 决定 |
| --- | --- |
| 成员和几何 | [按角色绑定](../../internal/fs/xfs/devices.go)。超级块通过 v5 CRC32C 和范围检查后，`sb_logstart` 为零表示外置。内置日志的区间才从数据盘可读范围中排除。拒绝给内置卷错配外置日志 |
| 日志身份与提交 | [解析单条记录内的完整事务](../../internal/fs/xfs/log.go)。核实 UUID、周期、物理位置、操作边界、数据校验、前驱和相邻位置。外部日志缺失、过短、链断裂或损坏则不据此交付。没有完整卸载标记时，作业仍带 `partial` |
| 已落盘的删除 | 已释放的 inode 和日志中的删除提交必须一致，复用前后的代次连续且创建时间一致，再核对较早版本的数据叉。检查当前空闲范围和其后的冲突认领 |
| 仅日志内提交的删除 | 只接受首圈、起始格式记录和实际链都在、活动尾可追溯的外置日志。盘面 inode 仍在分配树中，必须与旧日志中的对象号、时间、代次、链接数、长度、LSN、范围数量和每条范围逐项相符。只有更新的活动提交已明确释放该对象，才报告 `pending retirement`。仍按盘面已分配范围读取，再排除冲突 |
| 一起删除的目录 | [读取日志记录的部分目录页](../../internal/fs/xfs/removed.go)。用同一提交的头、尾、顺序索引和记录核对所属目录、物理地址、父目录、名字哈希、长度与尾标。校验目录链接存在的时间段和子对象当时代次。允许最后链接消失与释放 inode 分成两笔。所有历史名为 `proven=false` |

格式依据包括 [XFS 文档中的日志结构](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/journaling_log.asciidoc)、[Linux 日志记录](https://github.com/torvalds/linux/blob/master/fs/xfs/libxfs/xfs_log_format.h)、[块目录](https://github.com/torvalds/linux/blob/master/fs/xfs/libxfs/xfs_dir2_block.c)、[目录字段](https://github.com/torvalds/linux/blob/master/fs/xfs/libxfs/xfs_da_format.h) 和 [名称哈希](https://github.com/torvalds/linux/blob/master/fs/xfs/libxfs/xfs_da_btree.c)。

## 指定远端的实物对照

[造样脚本](../../test/create-xfs-members.sh) 只接受固定模式，在私有挂载空间以新建临时普通文件和它们自己的 loop 设备造样。核对挂载表及 backing file。异常停机只对这些一次性试验卷执行。退出时卸载、解绑，再由普通用户运行 DRE。参考 [XFS 挂载参数](https://man7.org/linux/man-pages/man5/xfs.5.html)、[冻结和解冻](https://man7.org/linux/man-pages/man8/xfs_freeze.8.html) 与 [xfs_io 文件系统停机行为](https://man7.org/linux/man-pages/man8/xfs_io.8.html)。不接受操作人员传入的设备路径。

数据区 1 GiB，外部日志 128 MiB。`d/f1` 到 `d/f50` 的长度为序号乘以 2003，内容根据原路径独立生成。写入后同步、冻结和解冻，删除文件及目录。其一在删除后模拟停机，其二正常同步卸载。[同镜像比较](../../test/xfsdevicebaseline.py) 的旧程序由实验环境提供，输入是同一对只读普通文件。每件按独立原件内容和正确名字分别判定。旧程序的清单本身不能证明内容正确。

| 同一批输入 | 旧 C 工具命中正文 / 路径 | DRE 命中正文 / 路径 |
| --- | --- | --- |
| 模拟停机，提供日志 | 50 / 50 | 50 / 50，2553825 字节，报告尚未回放 |
| 正常卸载，提供日志 | 50 / 50 | 50 / 50，2553825 字节 |
| 模拟停机，省略日志，按删除对象查询 | 0 / 0 | 0 / 0，明确缺日志 |
| 正常卸载，省略日志 | 49 / 0，长度由残留块尾零估算 | 日志方法 0 / 0。显式估算 49 / 0，不能算作长度已证 |

[自动验收](../../test/xfsdevices.py) 单独覆盖下面几种情况。

- S28 两个卷放在同一组 PV 的不同逻辑卷。异常停机后仍得 50 件，逐段核对最终 PV 的偏移与完整内容。
- 额外重复 8 轮正常卸载、5 轮停机的只列清单测试，每轮 50 个对象、50 条路径。上述计数不累加为不同原件。
- 逐项改变一份在盘 inode 的代次、出生时间、长度、范围，再更新 inode CRC。四轮各仅排除该文件，其他 49 件保留。缺日志、显式缺设备、短设备、一字节缺失、不一致 UUID、CRC、扇区、活动尾和前驱故障均未捏造删除对象。
- 目录页分别修改名称、所属对象、父目录和尾标并重算日志校验。四组均保留 50 个正文候选，撤销全部不可靠的路径。正常卸载的主卷分配查询同时发现当前空闲和日志里的历史认领。
- [稀疏元数据页](../DRIVER_GUIDE.md) 与 XFS 目录读取各运行 50 万次随机输入。复现使用 `go test ./pkg/history -run='^$' -fuzz='^FuzzBuffer$' -fuzztime=500000x` 和 `go test ./internal/fs/xfs -run='^$' -fuzz='^FuzzLoggedDirectory$' -fuzztime=500000x`。端到端用 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/xfsdevices.py "$DRE"`。

**限制。** 只验证过 Linux 小端格式、32 KiB 日志记录、单条记录内完整的事务。脏日志的路径要求完整首圈和可以逐项对照的提交。暂不拼接跨记录、跨圈的未落盘事务。历史目录覆盖仍能核实父目录的一级已删除短目录或单块目录。无日志的估算结果、实时设备、更多目录深度和破损卷另计。未以这些结果判定整体功能或商用工具等价。

## XF04a / XF05a / FS03g · 日志缺失且原长已清除

实现 `2f30126`，测试树 `ab8d736db220fe2ab648b0c62ac4773ba37dae71`。默认 `--driver xfs` 保持原行为。方法需随计划授权，可用 `--method standard` 同时保留标准查找。两种残留方法互斥。使用 `--list-only` 先查看，交付要显式加 `--allow-partial`，结果只有分片。无法证明名称时不能用它满足目录授权，估算也不能替代原件长度证据。

选取同一组 50 个正常卸载后的删除文件，只提供主卷。独立核对导出字节，长度相等、所有字节相等和路径分别计分。

| 方法 | 实际导出字节 | 原件逐字节对照 | 路径 |
| --- | ---: | --- | ---: |
| 旧 C 工具，缺外部日志 | 2553824 | 49 件正文与原长一致 | 0 |
| `--method residue` | 2654208 | 50 件均覆盖正确前缀共 2553825 字节，另外 100383 字节不计分 | 0 |
| `--method residue-trim` | 2553824 | 49 件与旧工具命中集合相同 | 0 |

`d/f24` 的原始长度 48072，最后一字节是合法的零。尾零估算与旧工具都只保留 48071 字节。原始分片保留 49152 字节，未知的块尾也可能含有无关数据。没有原长证据时，两种输出均不得升级成完整文件。

[残留提取](../../internal/fs/xfs/residue.go) 要求通过校验、空闲 inode、已清除的模式和长度等字段、非零出生时间和 LSN。仅接受从逻辑零开始连续且物理不重叠的普通 extent，并用当前空闲表及已知后续占用排除冲突。已有匹配历史时跳过残片。无法证明此前从未复用，不猜测断开的映射。估算最多向前查看 1 MiB。校验、归属等七种异常分别排除受影响对象，尾段缺 17 字节时不误裁。平台和数据范围与上节相同。

指定实验环境运行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/xfsresidue.py "$DRE"`，对照运行 [xfsdevicebaseline.py](../../test/xfsdevicebaseline.py) 的 `--mode clean`。另有 `go test ./pkg/fsdriver -run='^$' -fuzz='^FuzzEstimateTail$' -fuzztime=500000x`。
