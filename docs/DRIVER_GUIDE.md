# 怎样给 DRE 增加一种文件系统

**读者**　能用 Go 解析磁盘数据，准备增加一个文件系统驱动的开发者。最短路径是复制 [TinyFS 驱动](../examples/tinyfs/tinyfs.go) 和 [外部调用测试](../examples/tinyfs/tinyfs_test.go)，替换探测和遍历，再用自己生成的镜像逐字节对照。基础接口在 `pkg/fsdriver` 与 `pkg/dre`。簇链、定宽表和有效长度参见 [cluster 指南](CLUSTER.md) 与[独立例子](../examples/chain/chain_test.go)。按需使用 `pkg/btree`、`pkg/usage`、`pkg/layout` 与 `pkg/namespace`。

所有新旧驱动都要达到[六项统一验收标准](FS_ACCEPTANCE.md)。提交前对照[逐驱动记录](verification/FS05.md)，明确样本、预期与限制。

驱动可以枚举后，先跑[驱动一致性检查](DRIVER_CHECKS.md)。[仓库外示例](../examples/conformance/conformance_test.go)演示如何用一个空批、两份快照和一个空文件检查续扫及内容。正式作业还要验证授权、目录范围和交付。

TinyFS 是教学格式，盘面由测试代码独立写入。它没有注册到发行 CLI。以下接口仍在首版开发期，集成时请固定 Git 提交。

想看真实格式的完整例子，请按[卷头和只读校验](../internal/fs/cramfs/disk.go)、[目录和共享](../internal/fs/cramfs/tree.go)、[块映射](../internal/fs/cramfs/pages.go)、[登记驱动](../pkg/dre/engine.go)、[独立造样](../test/cramfs.py)和[验收结果](verification/CR-cramfs.md)阅读。CramFS 只需普通的单成员驱动。即使只有一个输入，页长也可能要从文件记录的组合推断，因此探测阶段允许保留未知的 `Probe.BlockSize`。

## 1. 先选扩展位置

先看[来源、层次与调用方向](SOURCES.md)，再用[方法与样本索引](FS_METHODS.md)查目标格式，再读[盘面要求与反例](FILESYSTEMS.md)。立项时写清哪一层提供合法输入、哪一层决定地址、谁判断对象版本、谁证明路径，以及某一份证据缺失时还允许交付哪些内容。对新驱动，请保留一个可独立生成、能用已知原件判分的测试入口。

| 目标 | 写在哪里 | 何时需要补公共能力 |
| --- | --- | --- |
| 想对未知间隔尝试一种有界解释 | [fsdriver.PriorChains](HYPOTHESES.md) 及[独立示例](../examples/hypotheses/hypotheses_test.go) | 仅在显式选择零假设后返回 `AssumedZero`，缺失、不可读、推测物理地址和确定空洞保持各自语义 |
| 缺少父索引，只留下多份部分重合的区间表 | [fsdriver.WalkChains](CHAINS.md) 和[独立例子](../examples/chains/chains_test.go) | 先按已知成员、版本及归属分组，再对所有重合部分核对类型与物理地址。完整性和最终长度仍需独立判断 |
| 重格式化后旧卷与现卷共用地址 | [usage.Reformatted](../pkg/usage/reformatted.go) 和[独立例子](../examples/reformatted/reformatted_test.go) | 旧卷方法绑定现卷占用与历史证据。现卷不参与文件枚举 |
| 已知覆盖前的块长，需要分析旧元数据 | [fsdriver.PriorLayout](PRIOR_TREE.md) 和[独立例子](../examples/prior/prior_test.go) | 仅为显式选择的历史方法绑定参数，默认探测保持独立。原始位置、所属文件和内容分别核对 |
| 打开时已枚举完整、有上限的对象清单 | [fsdriver.ObjectList](OBJECT_LIST.md) 和[外部示例](../examples/objectlist/objectlist_test.go) | 冻结顺序和诊断，按对象序号续扫。仍需逐次读盘时，自行实现 Scanner |
| 探测成本高，准备首次打开时不想重扫 | [fsdriver.PreparedDriver](PREPARED.md) 及[独立示例](../examples/prepared/prepared_test.go) | 在相同作业和视图中复用位置。支持从普通 Open 恢复，重放结果逐批一致 |
| 已知多个卷头位置，计数器和坐标各不相同 | [fsdriver.CheckGeometry](GEOMETRY.md) 及[独立示例](../examples/geometry/geometry_test.go) | 本地核对格式与校验，再比较身份及稳定参数。单独核实根和版本 |
| 只想比较不同历史块长的证据 | [fsdriver.BlockProber](BLOCK_PROBE.md) 及[独立示例](../examples/blockprobe/blockprobe_test.go) | 提供允许的尺寸和独立验证规则。可选实现 `BlockFormatProber` 声明多种证据。通用层检查覆盖范围、预算和页指纹，按候选集合判断 |
| 要在缺少原卷头的输入中枚举几种可能的页长 | [fsdriver.WalkPages](PAGES.md) 和[独立例子](../examples/pages/pages_test.go) | 先确定历史起点和范围。命中还要交给驱动核实页内结构、地址、身份和关联 |
| 文件碎片、多个来源或解压后的内容需要格式验证 | [filecheck.Scan](STREAMS.md) 和[独立示例](../examples/streams/streams_test.go) | 驱动负责映射，通用检查器处理单个逻辑视图的匹配、缺口和多解。引擎可按计划执行 |
| 连续或分片存储的 XXH64 校验 | [fsdriver.NewXXH64](../pkg/fsdriver/xxh64.go) 和[独立示例](../examples/checksums/xxh64_test.go) | 先确认数据完整，按格式提供种子。`Sum64` 是数值，`Sum` 追加大端字节。小端字段需先读成数值再比较 |
| 固件镜像的逻辑长度和外部填充 | [Linux ROMFS](verification/RO-romfs.md) | 报告可解释的长度与逻辑分配单位。检查根、父子和兄弟关系，目录别名须能指向已证明可达的目标 |
| 光盘与复合格式中不同目录树 | [UDF 卷与分区](verification/UD-udf.md)、[ISO 9660](verification/FS-iso9660.md) 和 [CS0 名字证据](NAMES.md) | 介质可以同时有多套目录。分别检查分区、描述符和名字。不能跨树给旧正文补名字 |
| 短记录需要 CRC16 | [CRC16IBM、CRC16ITU](CRC.md) 和[独立示例](../examples/checksums/crc16_test.go) | 低位先入和高位先入是两种算法。格式指定初始寄存器、字段排除或置零、结果字节序及证据上限 |
| 重叠区间或多个结尾需要 CRC 校验 | [fsdriver.IndexCRC32](CRC.md) 和[独立示例](../examples/checksums/crc_test.go) | 驱动决定覆盖范围、多项式、初值和缺失语义。跨缺口不能给出肯定校验 |
| 普通文件旧名 | [DirectoryFileHistorian](../pkg/fsdriver/directory.go) | 计划单独声明 `DirectoryFileHistory`，同时需要目录历史授权。只读报告分别记录原名、当前记录位置和相邻提交中的两份记录，不能推定文件内容或整条历史路径。 |
| 目录历史与相邻页共用 | [DirectoryHistorian](../pkg/fsdriver/directory.go) 与[区间验收](verification/ET08-intervals.md) | 只登记可复读的关系。`DirectoryJournal.VerifiedBetween` 限 0 到 16，序号和中间笔数须满足 `ValidInterval()`。目录观察不能赋予正文授权。构造公开结构时使用具名字段 |
| 原始名字节与目录授权 | [names.Path](NAMES.md)、[fsdriver.Named](../pkg/fsdriver/names.go) 和[独立示例](../examples/names/names_test.go) | 需要卷上的码表、规范化或名字比较方法时 |
| 同一时点，多个文件和系统区可能占用同一片物理空间 | [usage.FindOverlaps](CLAIMS.md) 和[独立示例](../examples/claims/claims_test.go) | 检查完整分配块。共享标识只能来自该格式已核对的引用，按成员、时点隔离 |
| 原始 DEFLATE 压缩流 | [Unit](UNITS.md) 和[带前置填充的例子](../examples/units/deflate_test.go) | 先核对外层格式。原始流可以从零字节开始，只有在容器明确说明时才能剥离填充 |
| 单个 Zstandard 帧在多个设备上 | [Unit](UNITS.md) 和[跨设备示例](../examples/units/zstd_test.go) | 先核对容器校验范围，再按顺序读齐。无内容校验时解码成功仍可能得到错误正文 |
| 一个封装包含多个压缩流，数据跨成员 | [fsdriver.SliceEncoded](UNITS.md) 与[独立示例](../examples/units/lzo1x_test.go) | 格式驱动验证边界、填充和顺序，每个流独立提交。解码后的局部读取用 SliceRun |
| 先写再覆盖、截断或重新扩展 | [history.ResolveRanges 和 fsdriver.SliceRun](RANGES.md) 与[独立示例](../examples/ranges/ranges_test.go) | 驱动确认同一对象、版本顺序、准确大小和哪些空洞有补零依据 |
| 同一数据流的映射分散在多份记录 | [fsdriver.JoinParts](PARTS.md) 和[独立示例](../examples/parts/parts_test.go) | 后段的身份或逻辑位置要依靠事务、溢出树或分配链才能确定时，先完成相应格式核验 |
| 缺原长、只剩部分直接指针 | [fsdriver.FragmentObject](../pkg/fsdriver/fragment.go) 和[分片示例](../examples/fragments/fragments_test.go) | 位置未知、跨变换单元或有父级版本冲突时 |
| 从分支或克隆视图查祖先 | [history.NewLineage 和 Inherit](LINEAGE.md) 与[独立示例](../examples/lineage/lineage_test.go) | 核实父边与每层查询范围。只有完整索引证明本层无此键才能继续，不从兄弟快照或当前头部取数据 |
| 字段从记录中间的一位开始 | [cluster.ExtractBits](../pkg/cluster/table.go) 与[14 位字段示例](../examples/chunks/packed_test.go) | 整张位表可用 `cluster.Table`。已经读入的变长记录也能复用同一位序逻辑，需传准确的字节范围 |
| 按索引引用本地和外部数据块 | [cluster.MapChunks](verification/ER-erofs.md) 与[独立示例](../examples/chunks/chunks_test.go) | 驱动核实编号、实际设备身份与长度、共享规则、空洞语义。设备编号和传参位置必须分开解释 |
| 有重复和损坏版本的物理块 | [flash.NewBlocks](UBI.md) 及[独立示例](../examples/flash/blocks_test.go) | 先判定卷身份、逻辑位置和各份数据的完整性。支持不满末块与稀疏地址 |
| 页和带外区分开采集、坏块与代次 | [flash.NewPages 和 Choose](NAND.md) 及[独立示例](../examples/flash/flash_test.go) | 驱动解释标签、序号、搬移证据与校验。缺少最新内容时禁止提升旧内容 |
| 同一共享卷的多份日志 | [history.NewCut 和 ResolveCut](CUT.md) 及[独立示例](../examples/cut/cut_test.go) | 驱动核实完整成员、槽位代次、可证明同步时点和交接顺序。缺少证据不能跨节点排序 |
| 按已核实的事务时点查询元数据 | [history.Index](../pkg/history/index.go) 与[外部示例](../examples/history/history_test.go) | 需要应用增量、处理跨卷时钟或重建中断事务时 |
| 镜像仅保留从卷首开始的一段 | [Volume.Truncated](TRUNCATED.md) 和[独立示例](../examples/truncated/truncated_test.go) | 用核实的原卷长度建立显式缺口。`Translate` 按字节投回授权范围，保留截断后仍有映射的其他逻辑片段 |
| 用已提交记录覆盖旧位置 | [Volume.Replay](REPLAY.md) 和[独立示例](../examples/replay/replay_test.go) | 驱动先核对时序与撤销，`Translate` 将最终文件逐段定位回原始成员，写入来源缺页时不能回读旧内容 |
| 日志只保存了元数据页的几个区域 | [history.Buffer](../pkg/history/buffer.go) 和[独立示例](../examples/buffer/buffer_test.go) | 需要经过多笔修改才能凑出字段时必须另行证明基线及顺序 |
| 同一驱动内选择不同恢复方法 | [fsdriver.MethodSelector](../pkg/fsdriver/features.go) 和[并发示例](../examples/methods/methods_test.go) | 需要新授权、独立来源或新的交付判据时 |
| 调用方提供了采集时的完整输入摘要 | [成员 SHA-256](MEMBER_CHECKS.md) 和[探测顺序示例](../examples/pairfs/pairfs_test.go) | 仍由驱动核对盘面身份、版本与成员关系 |
| 多个位置都应该是同一段字节 | [完整副本读取](REPLICAS.md)、[独立示例](../examples/replicas/replicas_test.go) | 同代同范围逐份检查，有效内容冲突不按多数决定 |
| 外部设备位图、整字内位序 | [cluster.Bitmap.Walk](CLUSTER.md)、[独立示例](../examples/bitmap/bitmap_test.go) | 空闲位含义、所属成员、机器字节序和独立汇总由驱动验证 |
| 按位图确定两个版本中哪页有效 | [cluster.PairTable](CLUSTER.md)、[F2FS 地址表与段表](verification/FS-f2fs.md) | 非活动页不能替代当前页，日志增量只在所属检查点内有效 |
| 按检查点固定对象表 | [选择根和固定视图](CHECKPOINTS.md)、[外部示例](../examples/checkpoints/checkpoints_test.go) | 不同代次和来源不能互相填洞 |
| 压缩的 inode、目录或索引 | [PageReader](UNITS.md) 和[跨成员读取示例](../examples/metadata/metadata_test.go) | 缺少编解码器、特定页校验或分段条件时 |
| 从一个有界卷恢复文件 | 新包实现 [fsdriver.Driver](../pkg/fsdriver/driver.go) | 现有运行区间不能表达内容或版本时 |
| 卷头和正文、数据和日志分布在不同设备 | 实现 `fsdriver.MultiDevice`，参考[双盘示例](../examples/pairfs/pairfs.go)、[独立日志](verification/M3-extjournal.md)、[数据和日志分属同一 VG](STORAGE.md)和 [XFS 三成员](verification/M3-xfs-devices.md) | 需要区间冗余或特定格式的设备映射时 |
| 用下界划分子树的索引 | [btree.Tree](../pkg/btree/tree.go) 和[复合键示例](../examples/trees/trees_test.go) | 分隔规则或值存放位置不同时 |
| 多段地址、镜像内分片、不同宽度的条带 | [`Volume.MapSections`](../pkg/fsdriver/sections.go) 和[可运行示例](../examples/sections/sections_test.go) | 需要校验或编码变换才能得到字节时 |
| 增加一种可雕刻格式 | [格式注册表](../internal/driver/registry.go) 和对应校验包 | 标记不足以发现、需要新的流式变换时 |
| 查询已知组合卷的任意一段 | [OpenGraph、Trace](STORAGE.md) 和[跨盘范围示例](../examples/trace/trace_test.go) | 目标层包含新映射语义，现有图不能表达时 |
| 引入分区、卷组、快照或多盘重组 | 新建提供只读视图的布局模块 | 成员授权、版本或冗余证据不足时 |
| 恢复容器目录 | 下层驱动分别定位对象，上层适配器调用 [namespace.Compose](../pkg/namespace/layers.go) | 缺少层顺序、路径重定向、数据层或扩展属性语义时 |

详见 [兼容性矩阵](FILESYSTEMS.md)。普通文件系统新增一个包、一个注册点和一组独立测试即可。上游应复用授权、预算、作业锁、校验、输出命名、冲突检查、回执和重放。

## 2. 从独立项目验证接入

在**指定远端实验环境**的仓库根目录执行。需要 Go 1.25 或以上。脚本每次创建临时独立模块 `example.org/contributor`，只复制示例与测试，用 Go 模块替换指向这份 DRE 源码，在关闭模块下载与 cgo 的条件下编译并实际运行。

```sh
DRE_REMOTE_LAB=1 scripts/verify-driver.sh
DRE_REMOTE_LAB=1 scripts/verify.sh
```

第一个命令验证仓库外可调用性。第二个还覆盖全库、竞态、CLI 回归、五目标纯 Go 构建。若要复核受控复合样本，在第二条命令末尾加 `--fixture "$FIXTURE_DIR/_1.cfs"`。脚本不包含账号、主机设定或通用磁盘操作。

**嵌入式注册。** 下面是调用方的核心代码。`q` 为准备好的 `dre.Request`，`review` 由宿主呈现计划并返回操作者批准的原 ID。生产环境中调用方还需鉴别身份，控制谁能发起和批准请求。

```go
func recoverTiny(ctx context.Context, q dre.Request,
    review func(dre.PlanSpec) (dre.Grant, error)) (dre.Report, error) {
    eng, err := dre.New(tinyfs.Driver{})
    if err != nil {
        return dre.Report{}, err
    }
    q.Drivers = []string{"tinyfs"}
    plan, err := eng.Plan(q)
    if err != nil {
        return dre.Report{}, err
    }
    grant, err := review(plan)
    if err != nil {
        return dre.Report{}, err
    }
    return eng.Run(ctx, plan, grant)
}
```

完整 import 和调用见 [TestPublicDriver](../examples/tinyfs/tinyfs_test.go)。原计划与批准值由宿主保管。中断后用同一组驱动重新创建 Engine，调用 `eng.Resume(ctx, plan, grant)`。`dre.Query(work, plan.ID)` 与 `dre.Explain(work, plan.ID, candidateID)` 只读取已提交状态。

**声明适用范围。** 可选实现 [Describer](../pkg/fsdriver/features.go) 的 `Features() fsdriver.Features`。保留入口 `Spec / Probe / Open`，未声明时返回的 `DriverInfo.Features` 为 nil。调用方通过 `eng.Describe()` 查询该实例，不能用内建列表代替外部注册结果。`Locate` 和 `MultiDevice` 由接口实现决定，无需重复填写。只有能读取留存快照时才填 `RetainedSnapshots`。能显示旧版不代表有直接删除恢复能力。`Codecs` 填入驱动实际识别和验证过的名称，不扫描机器上的软件。声明不扩大授权，也不会让未选择的驱动自动执行。

**内建注册。** 将真实驱动放在 `internal/fs/<name>`，在 [builtins()](../pkg/dre/engine.go) 列出其构造值，编译并确认 `dre capabilities` 包含新名字。同时维护[接入矩阵](FILESYSTEMS.md)的版本与证据，远端 `scripts/verify.sh` 会用 [test/capabilities.py](../test/capabilities.py) 对照可执行文件。如果新增一种尚未归类的输入，补充可复用方法、实际缺口和至少一个失败场景。用 `dre plan --driver <name> --source "$IMAGE" --work "$WORK" --output "$OUT"` 单开文件系统。组合时显式重复 `--driver lucene` 或 `--driver gzip`。默认仅选择 `lucene` 和 `gzip`，其他格式均需显式选择，外部注册只对该 Engine 生效。当前使用静态链接。第三方驱动是进程内可信代码，不能从待恢复镜像自动加载。

## 3. 实现驱动和可重放游标

| 方法 | 必须做 | 失败处理 |
| --- | --- | --- |
| `Spec() Spec` | 固定小写名字与版本，标识不得与格式或其他驱动冲突 | 解析、游标、所有权语义变更时提高版本。旧计划拒绝复用 |
| `Probe(ctx, volume)` | 仅读授权内最小元数据，核对魔数、版本、几何和结构一致性。命中时提供非空 VolumeID | 不匹配返回 Matched=false。认得但有不支持特性时返回 Matched=true 与 Unsupported。实际读取错误向上传递 |
| `Open(ctx, volume, probe)` | 用已核对的元信息建立会话，缓存限于本次作业。单设备驱动用 volume.Single | 记录真实缺失的成员，不能按传入顺序猜设备 |
| `Scanner.Next(ctx, cursor, limit)` | 从已提交位置开始。返回最多 limit 个完整对象、诊断、下一游标与 Done。可用 ScanFunc 实现 | 继续扫描时 Next 必须严格递增。遇到局部坏记录可记录 Issues 并前进。无法建立安全边界则返回错误 |

`Spec` 在计划期可调用，不能读取镜像。`Probe` 和 `Open` 只在批准后执行。会话重新打开时，不能依赖上次遍历遗留的内存。可以用分配组和组内序号编码游标，也可重建确定性索引。禁止依据 Go map 的遍历顺序分配批次。每次循环及长时间解码都检查 `ctx.Err()`。

当前实现每批最多 128 个对象和 128 条诊断。单驱动保存前 256 条诊断，批次数、检查点和对象数量都有上限。扫描覆盖用 `report.filesystems` 的状态和游标表达。`summary.scanned` 只统计雕刻字节，单开文件系统时保持 0。

## 4. 地址和内容

- `Volume.Single` 返回从 0 开始的授权卷。指定 `--read 4096:8192` 时卷内偏移 0 对应镜像绝对偏移 4096。`Run.Physical` 使用成员相对偏移，回执关联的 `Candidate.Content` 保留底层来源和物理位置。
- `fsdriver.Block` 与 `Add` 做乘加边界检查。`Slice` 产生零基子视图。`Exact` 适合不超过 16 MiB 的小元数据，必须同时检查错误和 ok。ok=false 说明不能获得完整输入。`View.Read` 按 Piece 流式返回，回调后如需保留字节必须复制。
- `NewWalkGuard` 用于防止簇链成环和节点数量失控。不同树根分别建立访问集合，允许合法共享。递归解析还要限制深度和总读取量。
- `Volume.Map` 按文件逻辑偏移把多个 Run 串联。正长文件覆盖 `[0, Size)`，按偏移递增，不留隐式洞、不重叠。空文件用 Size=0 且 Runs 为空。元数据内嵌且原样可读的数据可以直接引用其精确位置。经过修正或解码后内容发生变化时，必须先有可追溯的变换视图。
- `Data` 必须指向已登记成员。`Zero` 需要明确的稀疏或未写入证明。`Missing` 和 `Unreadable` 记录原因。`Inferred` 保留猜测依据，不自动作为已知正文交付。缺盘用已登记且 View 为空的成员表示。未知成员、区间越界和覆盖不完整会被拒绝。
- [多来源作业](STORAGE.md) 已接入切片、顺序拼接、等宽条带。单一目标视图会作为名为 `data` 的成员交给驱动。需要驱动自行解释多个成员时，用 `Storage.Attachments` 传入独立视图。参考[角色、范围和版本检查](STORAGE.md)及[七类跨盘反例](../examples/pairfs/pairfs_test.go)。不要把分散或缺失输入预先擅自拼成连续零填充文件。

### 删除、共享与二次分配

要把分配信息单独开放给引擎查询，给现有驱动实现 [usage.Provider](ALLOCATION.md)，有历史依据时再实现 `usage.Historian`。参见[第九个外部模块示例](../examples/allocation/allocation_test.go)。该查询只调用探测和占用方法，外部模块示例故意在 `Open` 中报错，以验证它不会误启动文件恢复。

若驱动可判断块的当前占用或历史变化，可通过 [usage.DiffFree](../pkg/usage/changes.go) 对比同一组前后两份完整空闲表，再按成员视图调用 [usage.New](../pkg/usage/index.go) 一次建索引。每条观察写明区间、来源和是否已核实。用 `Stamp` 表示同一时间线内的已提交顺序。不同卷、快照和不可比较的日志不能直接比较序号。用 `Assess` 查看分段及证据，或在已完成基础映射后用 `RestrictDeleted` 隔离冲突段。后者只会缩小可交付范围。参见 [ext4 和 XFS 的真实删除反例](verification/M3-usage.md)。

## 5. 对象、名字和权限

1. `Key` 用 Volume、Tree、Snapshot、Object、Generation、Stream 区分一个版本中的数据流。Volume 必须与 Probe 一致。目录链接集中放在同一 Object.Links。同一对象不能按硬链接数重复提交。相同摘要和物理地址都不足以合并不同版本。
2. `Status` 为 Deleted、Historical 或 Live。默认跳过仍在使用的文件，显式 `--include-live` 才纳入。当前回收目标为普通文件流，不创建设备节点、符号链接或镜像里的路径。
3. 路径用无盘符的规范相对名。父链未知可以不填，磁盘名字无法按原样表示时可用 [原始名字节接口](NAMES.md) 保留路径线索。检查 [目录页和单列线索](TREE.md)，确保未核实的链接不混进确定目录。只有驱动核实每一级父对象、代次和版本，才能将 Link.Proven 设为 true 并写出 Reason。限定目录时还要满足可见或曾在该目录删除的证据，隐藏项、未知项和同名前缀不通过。
4. `mapped` 表示映射完整，内容仍可能已陈旧。`partial` 表示有缺失、推断区间或需要独立核对的历史字节。`Object.RequirePartial` 可将已知长度但历史证据不足的匿名对象限制为片段，即使全部字节可读也必须经 `--allow-partial` 才能分段交付。禁止与 `Fragment`、命名路径、假设填零和独立摘要交付混用。只有允许片段才按逻辑偏移分开输出。回执的 Verified 表示复读实物与本次写入摘要相同。格式校验和版本正确性另计。
5. 在 Probe、Issues 和 Evidence 中只保留结构化的定位和判定理由。禁止把原始正文、密钥或完整原始缓冲放进报告。

可选的 `Link.Change` 用于解释[历史名称变化](verification/XF07-aliases.md)。使用 `fsdriver.NameChange` 记录同一时间线的两次观察。没有依据时保留零值。名称、父目录、目标身份、两个提交和先后关系必须能一起核对。任何变化记录都只能附着在有父目录、附解释且未经证明的旧名上。不能让这个字段影响目录授权。索引会保留可逆的名称原始字节。

## 6. 三个容易踩坑的扩展

**多设备写时复制。** 以 Btrfs 为例，卷内的逻辑地址须先通过该文件系统的映射树转换成成员位置。成员身份、树根和事务代次均需验证。同一数据区间可供当前树和历史快照引用。使用 [多成员测试](../pkg/fsdriver/driver_test.go) 检查盘序与缺失，用 [快照测试](../examples/tinyfs/tinyfs_test.go) 检查同号异版。[真实 Btrfs 接入实验](verification/BT-btrfs.md) 展示了系统块组引导、成员绑定与分代目录映射。见 [Btrfs 磁盘格式](https://btrfs.readthedocs.io/en/latest/dev/On-disk-format.html)。

**分层目录。** 以 [OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) 为例，各层先独立解析。按优先级从上到下把规范化条目传入 `namespace.Compose`。提供每层完整祖先和可信的层顺序，缺层显式标记 Missing。输出保留被遮蔽项的证据，分开记录 Metadata 和 Data。whiteout 隐藏下层同名项，opaque 隐藏下层子项。只有受信配置允许并能核实下层内容时，才为仅复制元数据的文件绑定正文。若确定文件占用了名字却无法核实数据源，可交给 `namespace.UnresolvedFile`。它遮住下层同名文件，也不能为更高层提供内容。确认启用目录重定向时，使用 [namespace.BindDirectoryMoves](OVERLAY.md) 验证受信上层与单个下层的目录身份，参见[独立示例](../examples/overlay/redirect_test.go)。其他未解析的 redirect 被拒绝。使用 [Overlay、OCI 与 Bind](OVERLAY.md) 适配两类目录清单，见[仓库外示例](../examples/overlay/overlay_test.go)。未支持数据专用层与跨路径 metacopy。见 [合并测试](../pkg/namespace/layers_test.go)。

**压缩和加密。** 使用 [Unit 接口及交付校验](UNITS.md) 和 [独立双成员例子](../examples/units/units_test.go) 接入已登记的解码器。 变换输入与解码后的文件偏移通常不等长。缺少一个压缩单元时，不能把可读的压缩前缀直接作为输出正文。先限定已授权输入，再核验变换后长度、校验和与读者身份。缺少合法解密视图时返回不支持或明确缺口。

## 只核对指定记录

`fsdriver.InodeInspector` 是可选接口。只适合按组编排、组内定长记录和位图定位的格式。其他布局可保留 `Driver` 原有实现，不要伪造组号。CLI 的 `--inspect-inode` 与 Go 的 `Request.InspectInodes` 均限定 1 至 128 个不同的正整数，先排序再生成授权。`Request.InspectGeometry` 可单独取卷布局。接口不能返回文件内容或发起导出。见 [ext4 示例及验收](verification/ET08-inodes.md)。

- `Probe` 和检查过程共用只读卷。驱动只读已授权的 `data`，返回相对于选定成员起点的区间。遇到重复编号、上下文取消、超额或来源变化，必须返回错误。不要在驱动中重开原盘。
- 先验证表、位图和保留对象，再按 `IncludeLive` 判断是否读记录。不得把未存校验写成通过。未核实的记录只报告已确认到的层级和具体原因。`observed` 只覆盖普通文件或目录的元数据。既不宣称正文完整，也不能用作恢复授权。
- `internal/engine.inspectInodes` 核对探测、驱动、序列化大小和重读结果。`internal/job.ValidInodeReport` 供执行、查询和续跑共用，检查逐项对应、区间、同组表起点及授权状态。离线检查没有读源，无法证明每个原始字节来自该盘。对布局和校验算法的判定仍由驱动负责。
- 至少验证有无在用授权、单记录损坏时邻居是否保留、共享依据损坏时下级字段是否为空、非法区间、超额、取消、不同规划不可复用、重新计算摘要后的错误状态以及多种存储入口。按实际格式另测版本和特性组合。

需要展示所有者和精确时间时，仅由支持 [Linux 记录详情](verification/ET08-inode-details.md) 的驱动声明 `InodeDetailInspector`。检查 `InodeOptions.Details`，只给本次可观察记录填入 `Fields.Details`。核对卷特性、系统布局、记录有效长度和计量单位。普通编号请求不能附带这些字段。测试须保留未授权报告，按同样编号双向检查授权不可换用。

[独立记录解码](verification/ET08-detached.md)只接受调用方已持有的字节。复用元数据解释逻辑，分开处理卷布局、分配和位置证据。不得把独立记录作为 `InodeInspector` 的编号观察或恢复候选。

支持 ext4 格式区间根或[传统指针](verification/ET08-pointers.md)的驱动可选择 `InodeMapInspector`。只有核实卷布局和记录标志后才可解释相应字段。两类布局不能混用。间接根只表示索引位置。只有 `InodeOptions.Map` 为真时返回 [声明和残留](verification/ET08-extent-slots.md)。检查器不跟随地址，不返回原始记录或内联内容，不把残留项作为授权读区间。测试须另用内核观察记录截短前的位置。

## 7. 提交前清单

- [ ] 按 [FS05](FS_ACCEPTANCE.md) 登记造样器、参考原件和关键元数据范围。六项全部通过，包含[同一源文件的不同授权位置](../test/fsranges.py)与[实际读取边界核对](verification/PF01-read-windows.md)，独立格式专项无已知退步。每个待验变体单列。

- [ ] 若原始大小或内容无法确证，设置 Object.Unresolved 并附原因。保留未决证据，避免把已截短的删除记录当作原始空文件。
- [ ] 使用独立造样器冻结原件、物理位置、对象版本、路径、有效区间和故障注入位置。不得把预期答案传给解析器。
- [ ] 单开新驱动，关闭雕刻。测可见、删除、空文件、同名复用、别名、稀疏、碎片、错版、链接跳转和越权目录。
- [ ] 同一镜像分别测试零偏移、非对齐切片和缺区。读短、越界、超大乘法、环路、取消、读取预算、截断、校验失败均有反例。
- [ ] 在中间批次停止，重新 Open 后恢复。验证不漏、不重、文件实物和回执一致，驱动版本变化拒绝旧断点。
- [ ] 运行外部模块测试、完整远端验证，再独立核对每份结果的实际字节。仅构建的平台保持未实测。
- [ ] 更新 [进度](../STATUS.md) 和 [验收记录](verification/M2-drivers.md)，说明不支持的磁盘特性、失败模式、测试命令和代码版本。

## 让清单与恢复计划对齐

[只列候选及按对象恢复](SELECTION.md) 使用同一套 `Probe → Open → Next`。元数据枚举期间不主动要求驱动交付正文。驱动可按自身需要检查结构和校验和，读量仍计费。必须保证同一输入与版本的枚举顺序、代次和结果稳定。若身份要素发生变化，提升 `Spec.Version`。[索引复用](INDEX.md) 时不再调用枚举接口。不得依靠扫描器私有缓存或宿主文件句柄才能解释已提交的映射。对象号可能在不同目录树、代次和快照中复用，独立数据流还须填 Stream。

## 找到了部分块，但没有原始 EOF

[FragmentObject](../pkg/fsdriver/fragment.go) 用于连原始长度都无法证明的孤立页。普通文件缺几个块但原长可信时，仍按既有大小用 `Missing` 表达缺口。孤立页的 `Runs` 只支持直接数据和未知段，不能提供经过证明的目录名，也不能自行造零。`Fragment` 保存原始窗口，内部区间相对窗口起点，回执换回原始偏移。

如需估算尾零，先保留原分片，再调用 [Volume.EstimateTail](../pkg/fsdriver/tail.go)。它只检查窗口内末尾的连续内容，按 4 KiB 逆序访问，调用方给定检查上限，最多 16 MiB。遇缺口、检查上限内全零等情况保留未裁剪范围，写明 `unknown`。观察到非零字节也只记录 `estimated`。为估算结果分配不同的版本标识，沿用原分片的授权限制。可参考[分片示例](../examples/fragments/fragments_test.go)及 [XFS 反例](verification/M3-xfs-devices.md)，合法文件可能本来就以零结尾。

先返回可以证明身份的对象，再返回没有父记录的分片候选。引擎按物理映射和原文件位置抑制后续的重复残片。分片需要 `--allow-partial`。详见[完整边界和样本](verification/M3-fragments.md)。

## 按提交查询历史元数据

先由驱动核实事务连续性与身份，再按提交次序而非原始环形序号建立 [history.Index](../pkg/history/index.go)。索引键可为树号、对象号和块号的组合。返回完整版本引用、撤销、缺失、冲突或无记录。只有 `Present` 可以进入后续读取与盘面校验。不能用当前页替换没有证据的历史页。

若本次提交只记录了部分页面，先按卷、树、页身份和提交分组。用 `history.NewBuffer(ctx, at, pageBytes, patches)` 建只读页。每个 `history.Patch{At, Offset, Data}` 都要来自这次提交，偏移相对页首。支持乱序、不重叠的 8192 个非空区间，单页上限 16 MiB。`Read(ctx, span)` 可跨相邻片段，遇未记录的字节返回 `ErrGap` 且没有半个字段。输入输出均复制，未覆盖区域不分配空间，不从其他时点借字节。驱动仍负责校验来源、身份和本次读取需要的全部字段。[XFS 块目录](verification/M3-xfs-devices.md) 利用同一页末尾的索引查找开头的名字。未记录的空闲区域不需要读取。

参考[外部示例](../examples/history/history_test.go)与[ext4 接入实测](verification/M3-history.md)。按旧时点还原索引后，对正文另查当前分配和后续写入。版本读取不决定交付权限。

## 按作业选择恢复方法

若一个驱动有多条可组合的恢复路径，可以额外实现 [MethodSelector](../pkg/fsdriver/features.go)。没有实现该接口的驱动仍走原有入口。参看 [ext4 三条路径](verification/M3-orphan.md) 与[独立示例](../examples/methods/methods_test.go)。

1. `Methods()` 返回最多 64 个唯一的短名称。各名称最长 48 字节，以小写英文字母开头，后续可含小写字母、数字和连字符。能力查询返回独立副本。方法名、语义或默认行为变化应更新驱动版本和[声明表](FILESYSTEMS.md)。
2. `SelectMethods` 接受已排序、去重检查通过的非空子集，返回具有同一 `Spec` 和成员契约的私有驱动。注册实例可被其他作业并行调用，不能在上面保存本次选择。计划和执行都会调用这个方法，禁止读盘。按需在 `Open` 初始化作业缓存。
3. 在 Go 请求中传入 `Methods: []string{"ext4.orphan", "ext4.journal"}`，命令行重复指定 `--method`。需要控制范围时请显式选择驱动。选择方法不扩大成员、目录、活文件和残片授权。未指定时按驱动默认值。
4. 一个对象同时命中多种方法时，由驱动合并证据并给出一个稳定键。不同快照和代次必须保留区别。示例并发执行四个作业并复核相同引擎实例的默认配置、两种选择、组合和重放。

## 同一起点残留多个卷头

[`usage.InitialVerifier`](../pkg/usage/initial.go) 是新卷的可选分配核对接口。在明确指定旧目标和独立摘要后，`VerifyInitial` 先核对新卷身份、驱动版本和已验证的格式化特征。`InitialMap.CheckFree` 检查旧日志的每个区间。缺口和分配冲突均不能算空闲，仍需保留历史未知的说明。没有可确认的初始状态应返回空提供者。见[外部示例](../examples/initial/initial_test.go)和[两种新卷](verification/M3-initial.md)。

[`fsdriver.Targeted`](../pkg/fsdriver/target.go) 为主动查找指定版本的可选接口。调用方设置 `dre.Request.ExpectedFile`。`WithExpectedFile` 只接收不可变值，必须保留驱动版本与成员约束。驱动只能枚举指定对象、代次、长度及主数据流，需在 `Historical` 或 `Deleted` 候选上设置 `RequireDigest`。记录来源，不自行落盘。引擎还会独立检查歧义、缺口、全文摘要与发布收据。见[仓库外示例](../examples/targeted/targeted_test.go)与[内置恢复路径](verification/M3-extent-digest.md)。

使用 [`InitialMap.Provisional`](../pkg/usage/initial.go) 时，`InitialFree` 计入 `Unknown`，不能算入 `VerifyContent`。旧名单日志方法只把这些区间作为待核验片段。需要按完整分配单元保护时，检查 [`WholeUnitHistory`](../pkg/usage/reformatted.go)，取同一身份、同一版本下按簇报告的历史，不能把常规的逻辑长度向上对齐到错误的坐标原点。示例见[旧名单事务](verification/M3-orphan-log.md)。

[`usage.PreparePrior`](../pkg/usage/prior_map.go) 为同一批旧文件构建只读分配索引。传入覆盖旧文件的成员范围、旧卷标识和条数上限，用 `Assess` 分别核对各个 `PriorFile`。跨度只覆盖实际映射。只有旧格式能确认文件内的洞，分配索引对未映射部分始终给出未知。不得从自由空间直接推断正文未变化。`PaddingProvider` 是独立可选接口。只有现卷确认对齐保留区且整个旧元数据记录得到保留区印证，才可用 `ReservedPadding` 辅助核对旧内联值。调用方仍须自行验证卷、校验和、映射和成员资格，不能用它放行普通数据块。参见[外部示例](../examples/reformatted/reformatted_test.go)和[真实文件系统应用](verification/M3-prior-orphan.md)。

[`usage.Reformatted`](../pkg/usage/reformatted.go) 由显式历史方法返回的驱动实现。`WithCurrentVolume` 在规划和枚举前各按需调用，接收 `PriorVolume` 与 `CurrentDriver` 选定的 `usage.Historian`。只创建私有副本，不可改变 `Spec` 或多成员约定。计划把现卷名称和版本存入 `CurrentFilesystem`。先核实旧身份、现卷身份与读区间原点，再用 `usage.InspectPrior` 对每个待核验字节检查现卷占用。只有通过内容校验才可产出对象。当前驱动仅用于探测、分配和历史查询，不能把其目录作为旧路径。参考[外部驱动](../examples/reformatted/reformatted_test.go)和[旧 ext4 日志](verification/M3-prior-journal.md)。

[`BackupProber`](BACKUPS.md) 用于单独盘点主位置和旧副本。驱动逐页核验并报告实际位置、身份与规范化的稳定字段。公共层复读每个页面，对同一 UUID 下的不同布局分别列证，不根据票数选择。可直接参考[仓库外示例](../examples/backups/backups_test.go)。

## 可选的无分区表找卷接口

如果只消费已知逻辑卷，原来的三个方法就够用。希望支持从大镜像查找起始位置时，再实现 [fsdriver.Locator](../pkg/fsdriver/driver.go)。参考 [ext](../internal/fs/ext4/locator.go)、[NTFS](../internal/fs/ntfs/locator.go) 与 [XFS](../internal/fs/xfs/locator.go)。

1. `Anchor()` 提供 2 到 256 字节的固定特征和相对卷起点的字节偏移。偏移上限为 16 MiB。特征与驱动版本进入授权计划。
2. `Locate(ctx, volume)` 收到从可能起点开始直至授权范围末尾的只读视图。验证几何、分组、身份或镜像记录。返回有证据的正长度。误命中返回 `0, nil`，读错和取消要向上传递。
3. 引擎在精确切片上再次 `Probe`，确认标识和块大小。命中的 `Probe.BlockSize` 必须为正。例如 ROMFS 报告 16 字节的逻辑分配单位，外层对齐填充不纳入文件系统长度。搜索不会调用 `Open`，不会从备份超级块、历史名称或命中数量推导交付权限。
4. 用 [pkg/layout](../pkg/layout/partition.go) 可以在自有只读视图上检查分区并取得零起点子视图。常规恢复作业通过计划中的分区号选择，避免在驱动内重复解码 GPT 或 MBR。

用 [fsdrivertest.CheckLocator](LOCATOR.md) 先验收单个已知起点。带固定目录的驱动和流式驱动都能使用。参考[仓库外示例](../examples/locator/locator_test.go)。测试要覆盖假标识、备份副本、越界声明、跨批次特征、缺口、游标续跑及同一卷在包裹镜像中的源地址。

## 按逻辑地址映射分段和条带

[分段映射示例](../examples/sections/sections_test.go) 可以作为驱动的一部分直接复制到独立模块。对一个包含多个段的地址空间，按以下顺序使用 [`Volume.MapSections`](../pkg/fsdriver/sections.go)。

1. 先核对设备号、卷身份、树根版本与块大小。把盘面上的设备号转换成授权成员的 ID。卷内的绝对物理位置必须扣除视图起点。禁止按盘面路径打开文件。
2. 将地址空间切成有序的 `Section`。`Logical` 可从非零地址开始，所有段合起来须完整覆盖声明的区间。缺少映射时明确给出 `Missing` 和原因。用同一个 `Member` 及 `Physical` 可表示被多处引用的同一段。
3. 线性段设一个 `Column` 和 `Unit=0`。多列段的 `Unit` 单位为字节，从第一列轮转。每段独立指定成员、起点和单元大小，尾行可不足整行。每列至少参与一次。`Zero` 只能来自格式已证明的空洞或逻辑零。没有成员的列不要附地址。声明过但实际缺席的设备自动标缺。
4. `Walk` 只把请求范围投影成成员区间，可用于查询元数据位置或生成 `Run`。构造文件候选时把输出的逻辑位置换算成文件内偏移，并检查总区间数。`Read` 读取实际数据，保留更下层的物理来源、坏区和重建依据。`Walk` 有地址仍可能读不到正文。
5. 这张表只描述地址关系。镜像取舍、校验重建、压缩解码和版本选择由有相应证据的层完成。每张表最多 65536 段、262144 列，每段最多 256 列，按请求展开条带。超过上限按已验证子树分批建立视图，保留版本和读取授权。不要生成单个超大文件区间列表。

### 同号对象的两层版本

用 [传统快照实验](verification/M4-lvm.md) 作为最小反例。两个 ext4 视图中的文件使用相同路径、inode 和长度，正文不同。引擎按主输入依赖链填入 `StorageVersion`。驱动独立填写卷、树、文件系统内的快照或回放分支、对象、代次和数据流。不能把日志序号写成存储版本，也不能按同号、同路径或同长补齐另一分支的缺口。提交新驱动时，至少覆盖同一卷两个根、同根多个名字、同号再分配，以及旧树损坏但新树同位置可读的情况。

### 可复用的 B+ 树遍历

[公共包 btree](../pkg/btree/tree.go) 支持每个内部键代表一个子树下界、实际值位于叶页的索引。先确定磁盘结构符合这个约定。使用上界分隔符、将值存入内部节点或允许同键连续出现的格式，需先做有依据的转换或采用专用遍历。不要直接套用。

1. 参照[仓库外复合键示例](../examples/trees/trees_test.go)定义键、引用、值。键比较器应给出全序。引用可以带父页声明的代次、层级及属主。`ID` 在同一树内唯一代表页位置，切换期望代次不可绕过环检测。每个根和快照独立调用。
2. `Read` 从授权视图中定位、验证、解码一页。先检查字节范围、记录数、长度和校验，再分配内存。遍历器处理跨页键域、重复引用、深度、页数和总键数。根深度为 1，最大为 64。根页可为空。
3. `Lookup` 只读取对应路径。确认不存在才返回 `false, nil`。`Walk` 按序遍历半开区间。第一个分隔键之前的前缀归第一支负责。传入 `Unbounded` 可以包含最大键。
4. 明确隔离的坏页可返回 `btree.ErrUnavailable`。开启 `AllowGaps` 时，非根坏页在遍历中产生 `Leaf.Gap`，该键域整体未知。点查及根错误始终上报。取消、预算、输入变更和结构冲突须直接返回错误。回调可能先收到可用记录，只有函数整体成功才可以据此确认不存在其他映射。

### 当前卷能读，不等于历史原件还在

构造文件映射时，真实稀疏孔洞用 `Run.State = fsdriver.Zero` 并说明文件系统内依据。有物理指针的段保留 `Data`。不要把底层的未分配、回读或未知映射自行折算成文件孔洞。读取已有状态的文件对象时可用 `Volume.MapObject(id, object)`。引擎在分级和导出两次使用同一规则。通用 `Map` 继续用于目录、日志等当前逻辑内容。

[精简卷反例](verification/M4-lvm.md)中，一段 64 KiB 正文在删除后被释放。原卷可以确定读值为零，旧文件里该段应为缺口。其他示例包括回读外部原卷、真正存放的全零字节、历史文件本身已知的稀疏孔洞。增加类似存储后端时，用 `Mapping.CurrentOnly` 区分只能支持当前读值的回退依据。

### 环形日志的物理位置

[Ring](../pkg/history/ring.go) 只检验一圈内的连续物理位置。以 `history.NewRing(first, limit, head)` 排除保留前缀，给出首个合法槽、上界和下一空槽。用 `Prepend(start, units)` 从最新记录向前走，参数始终使用同一种单位。每步成功返回新游标，失败保留原游标，用 `Head()` 和 `Remaining()` 报告断点。[独立示例](../examples/history/history_test.go)验证回卷、错位和不能重复使用槽位。

文件系统模块仍需给出提交依据、序号、所有权和占用长度。事务可以跨多页，页长之和必须包含格式规定的头、截断与对齐。节点日志、不同成员、不同历史窗口各自建环。双边证据不足的空提交不能用于跨越损坏。详见 [JBD2 试验](verification/M3-history.md)。

## 核对完整的双向叶链与根索引

有些格式可沿叶链枚举，也能从根逐层找子页。对应的公开入口是 [btree.Linked](../pkg/btree/linked.go)。[独立示例](../examples/linked/linked_test.go)故意让盘面顺序与宿主字符串排序不同。适合每个分隔键精确等于子树首键、每层都有相邻链接的 B+ 树。截短的分隔键、重键或只在一个方向有链接时应按该格式另作验证。

- 设置首叶、尾叶、根、层数、总记录数、页数和键数预算、键的总字节预算。零号为无链接，叶层编号为 1。空树只接受根和两端均为零、层数与记录数也为零。
- `Read` 校验页身份、端序、布局、记录边界和分配证据，再交付不可变的 `LinkedPage`。页的数据在遍历结束前都要有效，页面字节与值的内存上限由驱动另管。每个索引项用一个键和一个子页号，叶子每个键对应一个值。键是完整唯一的二进制身份，可以放进 Go 的 `string`。
- `Walk` 从首叶沿双向链接建立记录顺序，核对唯一性和总数。再用已有的 `Tree` 从根检查子页、下界、层级与引用。两个方向指向同样的所有叶子，且每层相邻链接相符后，才开始把数据交给回调。
- 格式比较规则明确时传入严格的 `Less`。留空时只能证明树与链结构一致。不能推导出名字的大小写、Unicode 等价性，也不能据此二分查找。目录授权仍需核对父链和另一份名称证据。
- [检验用例](../pkg/btree/linked_test.go)包括父键错位、重复和不可达页、反向指针、错误首尾、索引漏叶和预算不足。结构核验未完成时没有回调。进入回调后仍可被调用方错误或取消中止，应在函数整体成功后才提交结果。

远端运行 `go test -race -count=32 ./pkg/btree ./examples/linked` 和 `go test ./pkg/btree -run '^$' -fuzz='^FuzzLinked$' -fuzztime=500000x -parallel=8`，方法层与第 21 个仓库外示例通过。对具体文件系统的验证另列。

## 引用的是对象号还是块号

先查看[对象映射和试验](OBJECTS.md)。`history.NewObjectMap` 可按选定检查点、作用域和地址种类解析对象。物理块直接按指定成员换算，虚拟块接受有界的历史地址，临时对象只在当前检查点有效。参考[独立示例](../examples/objects/objects_test.go)的同号、失效、缺盘和错误回调。两层解析过程见[空卷试验](../examples/objects/formatted_test.go)。驱动负责认证映射来源、版本与物理内容。

## 副本本身还要分段或选择镜像

先验证地址树和各层校验域，按[分层块指针说明](POINTERS.md)构造 `history.Pointer`。每条路径必须独立覆盖整个单元。可复用[多段嵌套示例](../examples/pointers/pointers_test.go)与[OpenZFS 旧卷实验](../examples/pointers/openzfs_test.go)。每一层可以指定自己的字节序和判据。真实盘面上父指针和目标块确实出现过不同字节序。

## 卷内名称与比较

[卷编码与比较](ORDER.md)列出了 `names.NewOrder`、`BinaryOrder`、Mac Roman 的版本选择与未知字节的保留。比较器的相等结果用于识别冲突，目录授权仍核对完整祖先和原始名称。可直接参考 [exFAT](../internal/fs/fat/exmeta.go) 的表引导和[独立例子](../examples/order/order_test.go)。

## 只有离线导出的对象和块

先看[离线清单](INVENTORY.md)。由格式提供授权快照、池、原始键、代次和分段关系。`Manifest.Resolve` 核对整段再交给常规内容映射。可参考[三路轮转与显式版本](../examples/inventory/inventory_test.go)和[HDFS 分块校验](../examples/inventory/hdfs_test.go)。同名但不同代的副本不能替用。

## 驱动交付后如何比较前后两次结果

[交付比较](COMPARE.md) 按候选身份和文件内范围对齐结果，驱动需要保证对象代次、所属树、快照、流和存储版本稳定。不同名字不自动生成多份交付。参考 [TinyFS 的 TestComparePublishedRanges](../examples/tinyfs/tinyfs_test.go)，在同一镜像上逐步补足缺口，并检查快照各自的覆盖变化。
