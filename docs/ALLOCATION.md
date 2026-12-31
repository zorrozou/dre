# 查询当前占用与历史证据

旧文件的一个片段位于卷内 `[4096, 12288)`。现在这段空间有一半已重新分配。如果把整个文件按旧指针读回，就有可能把第二个文件的正文交给第一个文件。DRE 允许先向当前卷驱动提问，单独取回每一段的状态、证据来源和未覆盖范围。这个查询不读出旧文件正文供交付。当前空闲也不能证明旧内容还在。

若扩展程序需要在当前分配检查后反复读取空间范围，可查阅 [Go 空闲区间索引](verification/FC07-confirmed-ranges.md)的条件与上限。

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

- `--read` 授权完整的卷或容器范围。只需了解分布时，在 `plan` 里加 `--allocation-bins 16`。取 1 可得到整个选区的合计，最大 256，每个区间至少一个字节。`allocation.profile` 会替代逐条依据和明细段。若需追查某一处，在该区间单独创建明细查询，历史与旧文件投影也需单独计划。详见[空间分布和响应量对照](verification/IX02-allocation-profile.md)。

完成当前分配查询后，可用 `"$DRE" query --work "$WORK" --job "$PLAN_ID" --allocation-brief` 离线取回合计。已保存多个区间时，加 `--limit 3` 最多列出三个含已确认空闲字节的区间，按空闲总量排序。复查时用 `--snapshot` 固定版本。`checked_now=false` 指只读了工作目录。详见[离线查询的边界](verification/IX02-allocation-brief.md)。

`--inspect-allocation` 给出卷内问题的起点和长度，单位为字节。卷起点在镜像 73 时，查询 100 对应镜像 173。加 `--partition 1` 时相对选中的分区起点。也可用 `--storage` 提供已声明的存储图。
- 只选择一个声明 `allocation` 的文件系统驱动。默认 `--allocation-member data`。有独立成员时，由接受拓扑的驱动解释成员位置。历史查询需要 `--allocation-history` 和额外的 `allocation_history` 接口。未注册实现时计划拒绝。
- 元数据可能位于被问区间之外。访问仍受整个计划的成员、范围、缺口与预算限制。查询不运行文件恢复或雕刻，不输出文件，`summary.scanned` 为零。`summary.read_bytes` 是实际累计源读取量。`resume` 重新读取元数据，比对源身份、布局和完整分段结果，计入同一读取预算。默认只读元数据。若指定 [`--member-sha256`](MEMBER_CHECKS.md)，核对每个被指定的逻辑成员会额外读完整个成员。
- 计划绑定 `allocation/1`、成员、查询范围、历史开关、驱动版本和源信息。不能用同一授权追加恢复或变更区间。CLI 每次最多接受 `min(--max-candidates,8192)` 条观察，默认 4096。单次定宽表遍历至多 67108864 个单位。大型查询可按区间拆分，不能把用尽预算当成无冲突。

[XFS V4](verification/IX02-v4-space.md) 已知卷边界和全部组头时，可用 `--driver xfs --method v4-primary --inspect-allocation 4096:8192`。仅查询当前分配，不能混用历史开关或旧文件投影。显式选择的方法要实现 `usage.InspectionMethod`，计划和执行通过 `usage.ForInspection` 分别绑定。接口不会自动开放空闲雕刻。 `--method v4-owners` 另行[核对全卷现存认领](verification/IX02-v4-ownership.md)，会增加元数据读取。即使只有一组缺少 inode 信息，其他组的分配也不能作为全卷吻合的证据。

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

同一范围有多路证据的驱动可选择[为雕刻单独合并分配图](verification/FC07-overlay.md)，保留原始详细记录。

连续位图可用[单比特区间遍历](verification/IO01-packed-runs.md)按页读取。位含义和系统区复核由驱动决定，失败时不得保留已发出的前缀。

需要同时输出文件与限制雕刻搜索时，请按[有序分配图与完整文件认领](verification/FC07-ordered-files.md)分别验证两种能力。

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
| [XFS 共享次数](verification/XF03-sharing.md) | 两棵树都完整时核实映射总数，计入同一个文件在不同偏移的重复引用 | 数量不符但两方均显示占用时，保留占用并标记 `unconfirmed`，受影响的映射不导出 |
| [XFS 反向映射](verification/XF03-reverse.md) | 按每个物理区间分别保留 inode 和逻辑起点，区分属性、树页、未写入区间及系统元数据 | 必须核完该分配组整棵树。[实际交付](verification/XF03-owners.md)逐段核对。只说明当前声明，不能据此确定历史代次 |
| [XFS 共享空间](verification/XF03-refcount.md) | 同时核对按块号组织的空闲树与引用计数树。共享区间保留计数，写时复制暂存区只说明占用 | 完整记录互相矛盾时标为冲突。引用树缺页时不把该组未排除的空间认作空闲。计数本身无法指明具体文件 |
| [XFS 传统实时区](verification/M3-xfs-devices.md) | 在三成员示例中加 `--allocation-member fast`。文件系统主盘上保存的位图和独立汇总，按实时区分配单元返回字节范围 | 16 KiB 分配单位完整核查。相同偏移可在主区已占、实时区空闲。历史只取明确标为实时区的日志映射，位图变化保留 `history_unknown` |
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
| [NTFS](../internal/fs/ntfs/allocation_history.go) | 读取已释放 MFT 记录，检查扇区尾、标志、序列号、记录位图、非驻留属性与数据范围。普通流只取初始化部分。压缩流按实际存储簇记录 | 131083 字节非驻留数据截到 4107 字节，坏扇区尾和记录标志冲突拦截。另对 138916 字节 LZNT1 文件核对 4 个物理簇，共 16384 字节，含移走的第二个输入簇。驻留流没有独立外部簇。[跨记录扩展](verification/M3-ntlist.md)可按已释放主记录、承载记录和实例回查旧位置。孤立扩展记录及不支持的编码仍有缺口 |

在批准的实验机执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/retained.py ./dre` 及同条件的 `python3 test/ntfs.py ./dre`。参见[保留记录反例](../test/retained.py)、[压缩布局对照](../test/ntfs.py)、[Microsoft 记录头定义](https://learn.microsoft.com/en-us/windows/win32/devnotes/file-record-segment-header) 和 [FAT 规格](https://academy.cba.mit.edu/classes/networking_communications/SD/FAT.pdf)。

FAT32 的单张表允许至多 512 MiB，分段核对。超出该界限时不能用本历史入口为旧文件背书。上述观察仅来自本次还能访问的记录，不能衡量全部历史，也不能单独批准前一文件系统的恢复。

本轮远端常规与文件系统全套通过。五目标纯 Go 构建和九个外部示例均通过。两次 Linux amd64 CLI 的 SHA-256 为 `656cc52309e2fea21edce41097e310da717f04d21c7fdbf28b5ff2b95a8a96db`。

## FS01e.3、IX02　把风险定位到旧文件的字节

假设维护人员保存了格式化之前的文件映射，或旧卷解析器找到了有依据的区间。新卷已启用，原地址可能已改作他用。用 `--prior-file` 将同一位置的新卷证据换算为旧文件内的偏移。默认只查所选卷的 `data` 成员，需要其他成员时与 `--allocation-member` 合用。可选 `--partition` 或 `--read` 改变当前卷的原点。旧映射的 `physical` 必须已换算为相同原点。

例如，旧文件的 8 KiB 中间缺 1 KiB 映射，其余两段以字节为单位记录在 `old.json` 中。

```json
{
  "key": {"volume": "01234567-89ab-cdef-1234-000000000123", "object": "42", "generation": "9"},
  "size": 8192,
  "extents": [
    {"offset": 0, "physical": 1048576, "length": 4096},
    {"offset": 5120, "physical": 98304, "length": 3072}
  ]
}
```

```sh
"$DRE" plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver xfs --prior-file old.json > plan.json
```

按本页开头的流程核对计划、授权、查询。计划中的 `prior_file` 是已排序的副本。它和 `+prior-file/1` 一起纳入计划 ID，执行和重放均不再打开 `old.json`。逻辑范围不能重叠，多个逻辑范围可复用同一物理范围。文件键至少包含旧卷身份和对象号，允许记录树、快照、代次与数据流。最多接受 4096 个区间、32768 个投影段，原有计划、读取、证据数量和状态文件限制仍生效。查询会包含最小物理包络中的间隙。间隙只在外层占用报告中出现，不多算文件字节。

| `allocation.prior.segments[].disposition` | 解释及后续动作 |
| --- | --- |
| `current_use` | 当前已分配、共享或保留。隔离，不能仅凭旧指针交付 |
| `history_use` | 在新卷中找到已确认的认领、写入或释放记录。即使现在空闲也应隔离。认领过一个块不能证明块内每个字节都被重写 |
| `verify_content` | 可查询的证据显示空闲且未发现上述风险。仍需要独立摘要、应用校验或其他正文依据 |
| `unknown` | 缺旧映射、卷身份相同、未匹配、冲突、未确认或缺失证据。不能假设为零或推断内容完整 |

`offset` 是旧文件内的起点，`physical` 是新卷成员内的起点，`segment` 是 `allocation.segments` 的零基序号，再经 `references` 查证据。缺映射时后两项均为 -1。每个文件字节只计一次。若当前状态明确占用，另有历史认领时保留两类证据，计入当前占用。缺少其他证据不会抹除确证的风险。冲突或无法区分卷身份时归入未知。

**使用条件。** 旧文件早于当前卷、两者的地址原点和字节含义相同，均须由提供映射的人或程序另行证明。本查询不自动发现旧 inode，不比较异卷事务号，不处理跨编码单元、压缩长度变换或换盘重排。`completed` 只说明查询执行情况。整份报告只提供风险定位，零恢复候选、零交付。ET06 另处理旧卷重建和交付决策。

**扩展方法。** 新驱动只需实现本页的 `Provider` 与 `Historian`。使用 [usage.NormalizePrior 与 InspectPrior](../pkg/usage/prior.go) 可在只读视图上复用上述判断。通过 [Go 入口](../examples/allocation/allocation_test.go) 提供 `dre.Request.PriorFile` 还能复用计划、授权与重放。无须在旧卷解析器中写五个新卷分支。

### 五种新卷的独立对照

[造样脚本](../test/create-former.sh) 仅在隔离远端的私有挂载命名空间对自身新建的 384 MiB 普通文件操作。先建立 4 KiB ext4，写入并逐字节复核 324 MiB 旧文件，通过 FIEMAP 取得真实映射。卸载后改成另一份卷，写入存活文件和第二个文件，逐次同步再删除第二个文件。[判分脚本](../test/former.py) 从原始字节搜索这两种正文，独立反算每段的文件位置并验证对应证据。执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/former.py ./dre`。本轮每个旧文件都有 14 段物理映射。

| 新卷 | 已删除的已知正文，字节 | 被历史记录标记的字节 | 当前仍占用的独立对照，字节 |
| --- | ---: | ---: | ---: |
| ext4，1 KiB 块 | 11417 | 12288 | 4096 |
| XFS，4 KiB 块 | 11417 | 12288 | 4096 |
| NTFS | 11417 | 11417 | 4096 |
| FAT32 | 2951 | 2951 | 4096 |
| exFAT | 11417 | 11417 | 4096 |

五组被删除的正文在当前分配记录上都已空闲。已知正文合计 48619 字节均落在 `history_use`。前两组另包含块尾，对照时只把实际内容长度计入命中。每组单独核对的 4096 字节均落在 `current_use`。不将以上数字外推为恢复率。试验中把旧文件增加到 337 MiB 曾触发临时镜像空间不足，复现脚本固定为 324 MiB。

授权缺失、篡改对象号、越界、改变查询包络、混用恢复选项、未知字段和重叠映射均被拒绝。另有单元用例覆盖重复物理区间、前中后缺口、同卷、取消、溢出和放大上限。

[验证版本 0cae4a3](https://github.com/zorrozou/dre/commit/0cae4a3) 的远端常规和文件系统全套通过，含五目标纯 Go 构建和九个外部示例。Linux amd64 两次 CLI SHA-256 同为 `2067f2c887217fd8fcd8cd9631cf1fd2026d4feed0066169dc71eda5a94550ff`。

后续回归发现，内核有时把新 ext4 小文件放在旧文件映射以外。例如一次分配落在成员偏移 25695232，原先按原件长度要求覆盖全部字节的断言失败。现对 ext4、XFS 先读当前文件 FIEMAP。若小文件没有交集，扩充 32 MiB 并从两份原始映射中选一个完整落入旧文件的区间，再写入已知的 11417 字节。写后重新检查，地址变化即中止造样。全程不使用 DRE 的判断来选址。

两次强制扩充、八次 ext4 和两次 XFS 自然分配重测均通过，另重跑完整回归。上表中标记长度是首轮的实测值。扩充后，其他写过的空间也会计入历史使用，不能拿全部风险长度当作已知原件长度。

## 分配状态和证据可能来自不同的设备

多成员驱动可实现 `usage.MemberScope`，用 `AcceptAllocation(fsdriver.Slot) bool` 在计划和库入口声明哪些成员能作为查询对象。它不会得到读取句柄。未声明的提供者沿用既有逻辑。驱动内仍须按成员和盘面核实证据。[ext4 外部日志](verification/M3-extjournal.md) 可提供主卷已释放区间的依据，不能将日志的位置当作主卷的分配单元。换错日志只会让历史变为未知，已核对的当前空闲空间仍有独立依据。
