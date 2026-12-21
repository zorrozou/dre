# 查询当前占用与历史证据

旧文件的一个片段位于卷内 `[4096, 12288)`。现在这段空间有一半已重新分配。如果把整个文件按旧指针读回，就有可能把第二个文件的正文交给第一个文件。DRE 允许先向当前卷驱动提问，单独取回每一段的状态、证据来源和未覆盖范围。这个查询不读出旧文件正文供交付。当前空闲也不能证明旧内容还在。

## 使用

只在已授权的隔离实验环境用只读普通文件。令 `DRE` 为实验程序，`IMAGE` 为卷镜像，`WORK`、`OUT` 为两个独立的空目录。使用已有的计划确认流程。

```sh
"$DRE" capabilities --details
"$DRE" plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver ext4 --inspect-allocation 4096:8192 > "$LAB/plan.json"
# 核对计划并取得 PLAN_ID 后
"$DRE" run --plan "$LAB/plan.json" --approve "$PLAN_ID"
"$DRE" query --work "$WORK" --job "$PLAN_ID"
```

- `--read` 授权完整的卷或容器范围。`--inspect-allocation` 给出卷内问题的起点和长度，单位为字节。卷起点在镜像 73 时，查询 100 对应镜像 173。加 `--partition 1` 时相对选中的分区起点。也可用 `--storage` 提供已声明的存储图。
- 只选择一个声明 `allocation` 的文件系统驱动。默认 `--allocation-member data`。有独立成员时，由接受拓扑的驱动解释成员位置。历史查询需要 `--allocation-history` 和额外的 `allocation_history` 接口。未注册实现时计划拒绝。
- 元数据可能位于被问区间之外。访问仍受整个计划的成员、范围、缺口与预算限制。查询不运行文件恢复或雕刻，不输出文件，`summary.scanned` 为零。`summary.read_bytes` 是实际累计源读取量。`resume` 重新读取元数据，比对源身份、布局和完整分段结果，计入同一读取预算。它不会为整个镜像做内容指纹。
- 计划绑定 `allocation/1`、成员、查询范围、历史开关、驱动版本和源信息。不能用同一授权追加恢复或变更区间。CLI 每次最多接受 `min(--max-candidates,8192)` 条观察，默认 4096。单次定宽表遍历至多 67108864 个单位。大型查询可按区间拆分，不能把用尽预算当成无冲突。

## 读懂结果

`report.allocation` 记录驱动和探测、成员、版本、范围及状态。`segments` 从问询起点覆盖到终点，每段的 `references` 是 `evidence` 中的零基序号。坐标为左闭右开。可从状态和证据复算四个字节计数。

| 分段结果 | 计数 | 对旧数据的意义 |
| --- | --- | --- |
| `used`、`shared`、`reserved` | `occupied_bytes` | 当前占用、共享或保留，不能用作无争议的旧正文。并不证明发生了哪次写入 |
| `free` | `free_bytes` | 该来源当前显示空闲，仍需独立的旧文件和内容依据 |
| `unknown` | `unknown_bytes` | 缺少可读证据、超出已知几何或某份必要副本不可用。不能填零或认作空闲 |
| `conflict` | `conflict_bytes` | 有效来源互斥，保留双方证据 |

历史事件另以 `claim`、`write`、`release` 表达。`unordered` 表示缺乏与查询者可比较的时间顺序，`unconfirmed` 表示证据未确认。即使所有区间都有当前位图，`completed` 也只表示该查询按声明执行。判定旧版可交付还需结合本卷历史、独立摘要、内容校验与权限。文件正文缺失和位图缺失是两个不同的问题。

## 驱动如何接入

[外部模块例子](../examples/allocation/allocation_test.go)只依赖公开包。先在 [fsdriver.Driver](../pkg/fsdriver/driver.go) 上增加 [usage.Provider](../pkg/usage/provider.go) 的 `Allocation` 方法。算法按以下顺序执行。

1. 引擎在计划阶段用接口判断能力，执行后才探测有界卷。`Probe` 无法匹配时返回 `not_matched`，无法安全解释时返回 `unsupported`。这两类查询范围全部保持未知。
2. 驱动按 `Query.Member` 取得独立的成员视图，核实卷身份和分配几何。用 `Query.Units` 把位表裁成连续区间，树记录用 `Query.Clip` 取交集。区间必须完全落在问题范围内。观察写明来源、可靠性、可选的对象和事务依据。回调报错必须停止。
3. 有历史能力的驱动另实现 `usage.Historian.AllocationHistory`。事件顺序只在同一时间线内可比。当前查询不得把过去的释放转换为当前空闲。
4. `usage.Collect` 先验证所有观察，`Index.Assess` 按交集分段并稳定排序。无证据处保留未知。`usage.Inspect` 返回完整报告。项目和驱动之间不传递工作目录或输出句柄。调用方必须在同一成员、同一来源和同一版本内使用索引，不跨作业缓存。普通文件的 `raw/1` 只是读法版本，无法单独标识一张盘。
5. 新增 [能力声明对照](FILESYSTEMS.md) 和外部原件核验。参照 [回归脚本](../test/allocation.py) 检查非零起点、成员缺失、跨块、重放、取消、无效输入以及对损坏元数据的保守判断。

## FS01e、IX02 第一阶段验证

远端隔离 Linux amd64，合成离线镜像。2026-12-21。运行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/allocation.py ./dre`，也已经接入 `scripts/verify-filesystems.sh`。额外依赖 dumpe2fs、xfs_db、ntfscat 和 ntfscluster。测试程序以普通用户工作。私有挂载只用于创建 FAT 系列的新样本。

| 格式和实现 | 独立依据 | 对照和故障结果 |
| --- | --- | --- |
| [ext4](../internal/fs/ext4/allocation.go) | [内核块位图](https://docs.kernel.org/filesystems/ext4/bitmaps.html)、[组描述符](https://docs.kernel.org/filesystems/ext4/group_descr.html)、dumpe2fs | 8192 块逐项一致。坏校验或缺一字节时相应位图不可用。正文缺口不会把已占位置改成空闲 |
| [XFS](../internal/fs/xfs/allocation.go) | [分配组](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/%2B/refs/heads/master/design/XFS_Filesystem_Structure/allocation_groups.asciidoc)、xfs_db 按组读 BNO 叶 | 98304 块逐项一致。AGF 遗失限制到第 1 组。未列入该空闲树的元数据和备用块一并受保护，不推断文件归属 |
| [NTFS](../internal/fs/ntfs/allocation.go) | [Microsoft 卷位图](https://learn.microsoft.com/en-us/windows/win32/api/winioctl/ns-winioctl-volume_bitmap_buffer)、ntfscat 读取记录 6，ntfscluster 定位 | 12287 簇逐项核对。丢失一字节仅 8 簇未知，未覆盖尾部不能认作空闲 |
| [FAT32](../internal/fs/fat/allocation.go) | [FAT 规格](https://academy.cba.mit.edu/classes/networking_communications/SD/FAT.pdf)、独立原件和双表偏移 | 存活和删除位置分别核对。单表改空时恰好一个簇冲突。再丢另一份相应条目时该簇未知 |
| [exFAT](../internal/fs/fat/allocation.go) | [exFAT 规格](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification)、原件及活动位图 | 当前占用和删除后的空闲区分，位图一字节缺失只影响相应 8 簇。系统文件引导失败时范围可能扩大 |

19 个作业均验证了拒绝错误授权、无文件交付和重放。最大单次读取为 97408 字节，受这些固定样本的大小和元数据布局影响。给定条带重组接 GPT 后，4272 字节的已删除文件与直连卷给出相同的分段和证据。对区间裁切执行 `go test -run '^$' -fuzz '^FuzzAllocationGrid$' -fuzztime=20s -parallel=4 ./pkg/usage`，3349065 次变异无失败。

这批样本只验证当前占用及公共扩展点。重格式化后的旧卷定位、历史事件、重新释放、旧 inode 和摘要交付需分别补证。当前 FAT 分配查询未遍历所有目录交叉认领，ext4 组描述符整表不可读可能同时影响其他组。对照结果不能换算成生产恢复率。

全套回归通过，含 9 个仓库外示例、9 个驱动声明、5 个纯 Go 构建和私有挂载实验。Linux amd64 两次 CLI SHA-256 均为 `eb54d9ef1127a349c994fae64e2d2205e942021a7bdaafd435c23221d373c97e`。

## FS01e.2、IX02　查询先占用后释放的范围

`--driver ext4 --inspect-allocation 4096:8192 --allocation-history` 会在当前位图之外查询可验证的 JBD2 事务。`--driver xfs` 的相同参数查询 XLOG。读取预算应包括日志，可能大于只问当前状态时的代价。时间线上有一条 `release`，只能说明相应空间曾经被释放。重新认领与旧内容被改写需要各自的依据。

- [ext4](../internal/fs/ext4/allocation_history.go) 复用[已提交的 JBD2 事务和位图变化](verification/M3-usage.md)。时间线包含卷和本次保留的日志序列首尾。`order` 为该连续序列中的先后，原始事务号记录在来源。可见的日志目标块也会保留。并非每次用户写入都会写入日志。参见 [内核 JBD2 说明](https://docs.kernel.org/filesystems/ext4/journal.html)。
- [XFS](../internal/fs/xfs/allocation_history.go) 保留日志中 inode 的认领。另按 [XFS 日志格式](https://github.com/torvalds/linux/blob/master/fs/xfs/libxfs/xfs_log_format.h) 和[缓冲区回放方式](https://github.com/torvalds/linux/blob/master/fs/xfs/xfs_buf_item_recover.c) 读取同一已提交事务中的 AGF 与块号空闲树。要求日志自身校验、UUID、位置、层数、记录顺序、总计和最长空闲段均吻合。日志中的缓冲区 CRC 可能仍是刷盘前的值。仅取有完整前缀的单叶根，禁止用现盘补足未记录字节。丢失一侧、缓冲区撤销、非连续脏块、分裂树和证据冲突时中断比较。
- 其他按区间记录空闲空间的驱动可使用 [usage.DiffFree](../pkg/usage/changes.go)。驱动先证明同一范围的两个完整状态可按从旧到新的顺序比较。公共层核实边界、递增和不重叠，按差集给出认领与释放。若只剩一张空闲表，就不能构造状态变化。`Index.Visit` 保持原始证据不变，只向请求者交出相交区间。
- `history_unknown` 表示被查范围的历史来源有缺口，当前分配仍可独立有效。没有观察到某次变化不能反证它没有发生。当前能力不包括完整环形日志重放、任意多层 XFS 空间树与覆写时间推断。

### 独立验收

远端执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/allocationhistory.py ./dre`。[造样](../test/create-kernel-image.sh) 先记录两个文件各自删除前的 FIEMAP，再用[独立判分器](../test/allocationhistory.py)按物理块逐个验证。当前查询中两个文件对应的数据块均空闲。对每一块核对事务顺序和是否与第二份文件重叠。

| 文件系统 | 原文件块数 | 释放、再次认领、再释放 | 对照结果 |
| --- | ---: | ---: | --- |
| ext4 | 1024 | 512 | 重叠 2 MiB，两段。位图变化与各次映射一致 |
| XFS | 6144 | 3072 | 重叠 12 MiB，空间树变化和另一 inode 的记录相符 |

同一位置额外查询 73 字节，事件严格裁剪。分别破坏中间事务校验和制造一个不可读字节，当前分配结论保持不变，历史不足标为部分完成。22 种 XFS 缓冲区、树、组和地址损坏逐一核对，不跨损坏记录比较。测试是小镜像的定点验证。每次造样的实际分配由 FIEMAP 给出。

远端复查时，`FuzzFreeTransitions` 首次按 20 秒限时运行，在约 199 万次后返回 `context deadline exceeded`，没有可重放的失败输入。无法据此确定原因。改用 `-fuzztime=2000000x -timeout=180s -parallel=3`，`FuzzFreeTransitions` 与 `FuzzSpaceLog` 各完成 200 万次。另在地址上界穷举 8 个位置的 65536 种状态变化，三轮竞态检测均通过。常规和文件系统全套通过，Linux amd64 CLI 两次 SHA-256 同为 `458f3295b9b1ba117aa55ad2acda76687c3be27d457eec3d357f1a3d15a8dca9`。

## FS01e.2b、IX02　没有可比较事务号时

`--allocation-history` 还可以查询 NTFS、FAT32 和 exFAT。与日志类驱动共用观察与分段结果。`claim` 只说明检查通过的文件记录曾指向这段位置。没有可比较的提交次序时，不虚构 `timeline` 或 `order`，段上标 `unordered`。`history_unknown` 表示还有无法解释的历史来源。当前空闲和历史不确定可同时出现。

| 驱动 | 取证范围 | 边界与负例 |
| --- | --- | --- |
| [FAT32](../internal/fs/fat/allocation_history.go) | 核对主备引导、FSInfo 签名和计数边界、清洁卸载和错误标志、两张镜像 FAT 全表一致。删除短项只认其直接声明的首簇和相应长度 | 正常主备空闲计数提示允许不同。219 字节短件只标出 219 字节。长件的断链只标 512 字节。破坏三个 FSInfo 签名、备引导、备份 FSInfo、范围外表项、两种标志、表尾缺口共九个反例均不采信。FAT12 与 FAT16 只开放当前分配，历史查询标未知 |
| [exFAT](../internal/fs/fat/allocation_history.go) | 先核对系统文件、条目组、整组校验和、名称和起始位置。NoFatChain 采用已验证的完整几何与有效长度 | 13319 字节的连续流，缩短有效长度后只标 4231 字节。错误组校验、名称、超大数据长度或脏卷不采信。非连续流只按已知起点标记，不猜历史后继 |
| [NTFS](../internal/fs/ntfs/allocation_history.go) | 读取已释放 MFT 记录，检查扇区尾、标志、序列号、记录位图、非驻留属性与数据范围。普通流只取初始化部分。压缩流按实际存储簇记录 | 131083 字节非驻留数据截到 4107 字节，坏扇区尾和记录标志冲突拦截。另对 138916 字节 LZNT1 文件核对 4 个物理簇，共 16384 字节，含移走的第二个输入簇。驻留流没有独立外部簇。扩展记录、属性列表及不支持的编码保持未完成 |

在批准的实验机执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/retained.py ./dre` 及同条件的 `python3 test/ntfs.py ./dre`。参见[保留记录反例](../test/retained.py)、[压缩布局对照](../test/ntfs.py)、[Microsoft 记录头定义](https://learn.microsoft.com/en-us/windows/win32/devnotes/file-record-segment-header) 和 [FAT 规格](https://academy.cba.mit.edu/classes/networking_communications/SD/FAT.pdf)。

FAT32 的单张表允许至多 512 MiB，分段核对。超出该界限时不能用本历史入口为旧文件背书。上述观察仅来自本次还能访问的记录，不能衡量全部历史，也不能单独批准前一文件系统的恢复。

本轮远端常规与文件系统全套通过。五目标纯 Go 构建和九个外部示例均通过。两次 Linux amd64 CLI 的 SHA-256 为 `656cc52309e2fea21edce41097e310da717f04d21c7fdbf28b5ff2b95a8a96db`。
