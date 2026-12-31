# 文件系统开发方法与样本索引

选格式先查[兼容性矩阵](FILESYSTEMS.md)，其中有盘面资料、必须验证的反例和支持边界。本文用同一组输入回答“可以复用哪些方法、剩下的代码写在哪里”。实际可选驱动以 `dre capabilities --details` 为准。

| 当前判断 | 输入数 | 落地动作 |
| --- | ---: | --- |
| 样本 | 17 | 确认已有驱动的具体版本、限制和对应试验。合并目录和 OCI 两项共用 `overlay` |
| 驱动可接 | 25 | 可以着手写专有模块、注册和样本，实际接入中仍可能暴露缺口 |
| 补共用层 | 0 | 先为缺少的通用方法准备跨格式反例，避免将某一种磁盘格式写进公共层 |
| 需输入 | 33 | 先明确可得的元数据、数据、时点或格式证据，再决定能恢复什么 |

75 项里有 16 个注册的文件系统或目录层驱动覆盖了部分样本。文件雕刻驱动另外计数。主机平台、存储组合、快照和删除恢复能力仍须分别验收。表中的方法是可复用入口，有些驱动尚未改用这些方法。补共用层为零仅表示本轮已辨明的共用缺口都有可运行的接口示例，不能推断所有专有行为都能实现。

写好模块后可用 [fsdrivertest.Check](DRIVER_CHECKS.md) 复核接口。这个工具也用于内置驱动的验收，不计入下列磁盘方法。

## 先确定接入位置

- 只有一张完整卷的磁盘格式，按[驱动指南](DRIVER_GUIDE.md)实现 `Spec`、`Probe`、`Open` 和 `Scanner.Next`，再注册及验证。公共基线包括 `Volume`、`View.Read`、`Exact`、`Block`、`Slice`、`Object`、`Run` 和 `MapObject`。下表不在每行重复这些方法。
- 需要先组卷时，通用分区、MD 和 LVM 放在[存储图](STORAGE.md)。Btrfs 的块组或 XFS 的实时区需要先解读文件系统元数据，留在对应驱动。
- 名字和正文来源分离时，在[目录层](OVERLAY.md)完成合并。跨服务、多节点或分布式输入先准备被授权且可复核的快照和清单。盘内或归档内的路径不得自动触发对外访问。
- 列清单、目录与版本选择、交付授权、读写预算、断点和索引复验由引擎负责。新模块不直接打开来源、连接远程服务或写恢复文件。

## 公共入口

| 表中简称 | 公开符号 | 复用边界 | 示例或实测 |
| --- | --- | --- | --- |
| `PreparedDriver` | [`fsdriver.PreparedDriver`](../pkg/fsdriver/prepared.go) | 同次探测至首次打开传递临时结果，普通打开仍须独立核对并复现 | [仓库外示例](../examples/prepared/prepared_test.go) |
| `CheckGeometry` | [`fsdriver.CheckGeometry`](../pkg/fsdriver/geometry.go) | 对不同位置的卷头比较相同身份与稳定字段。保留坏页、缺口和有效分歧 | [仓库外示例](../examples/geometry/geometry_test.go) |
| `BackupProber` | [`fsdriver.BackupProber`](../pkg/fsdriver/backups.go) | 在单个成员按位置列举有效的卷头，提供稳定布局和校验页 | [仓库外示例](../examples/backups/backups_test.go) |
| `SurveyBackups` | [`fsdriver.SurveyBackups`](../pkg/fsdriver/backups.go) | 复读每个页面，分开标记主位置、单份、印证和冲突 | [仓库外示例](../examples/backups/backups_test.go) |
| `DirectoryParentInspector` | [`fsdriver.DirectoryParentInspector`](../pkg/fsdriver/directory.go) | 独立授权采集现存目录名。普通现存文件名不得进入该报告 | [仓库外示例](../examples/directory/inspect_test.go) |
| `DirectoryFileHistorian` | [`fsdriver.DirectoryFileHistorian`](../pkg/fsdriver/directory.go) | 单独核对相邻提交中的旧文件名、分配状态和释放证据 | [仓库外示例](../examples/directory/inspect_test.go) |
| `DirectoryHistorian` | [`fsdriver.DirectoryHistorian`](../pkg/fsdriver/directory.go) | 单独授权后核对已提交的历史名字、当前父页和释放记录，保留每个观察的来源位置 | [仓库外示例](../examples/directory/inspect_test.go) |
| `DirectoryInspectionMethod` | [`fsdriver.DirectoryInspectionMethod`](../pkg/fsdriver/directory.go) | 由已选方法单独声明目录槽检查，不继承普通恢复能力 | [仓库外示例](../examples/directory/inspect_test.go) |
| `UntrackedDirectoryMethod` | [`fsdriver.UntrackedDirectoryMethod`](../pkg/fsdriver/directory.go) | 额外的目录诊断方法，对没有当前索引记录的名称做单独标识，不得用于文件恢复 | [旧 XFS 目录对照](../test/xfs_v4_untracked.py) |
| `ForDirectoryInspection` | [`fsdriver.ForDirectoryInspection`](../pkg/fsdriver/directory.go) | 计划与执行分别核实方法和目录检查器，不能借用普通驱动的能力 | [仓库外示例](../examples/directory/inspect_test.go) |
| `DirectorySlot` | [`fsdriver.DirectorySlot`](../pkg/fsdriver/directory.go) | 保存目录项边界、编号保留宽度及空段证据。类型未知单独计数 | [仓库外示例](../examples/directory/inspect_test.go) |
| `DirectoryInspector` | [`fsdriver.DirectoryInspector`](../pkg/fsdriver/directory.go) | 提供只读的目录页、原始名字节和当前分配依据。与对象恢复及导出授权隔离 | [仓库外示例](../examples/directory/inspect_test.go) |
| `BlockFormatProber` | [`fsdriver.BlockFormatProber`](../pkg/fsdriver/blockprobe.go) | 按显式选择的格式核验块长，报告每种格式的支持根和前缀，保留未命中项 | [仓库外示例](../examples/blockprobe/blockprobe_test.go) |
| `BlockProber` | [`fsdriver.BlockProber`](../pkg/fsdriver/blockprobe.go) | 只读检查指定块长，驱动报告每一种尺寸的依据，引擎核对样页并限定结论范围 | [仓库外示例](../examples/blockprobe/blockprobe_test.go) |
| `PriorChains` | [`fsdriver.PriorChains`](../pkg/fsdriver/prior.go) | 仅为支持历史区间组合的方法绑定搜索预算。未知间隔需要显式选择零假设，读到的范围与假设范围分开记录 | [仓库外示例](../examples/hypotheses/hypotheses_test.go) |
| `WalkChains` | [`fsdriver.WalkChains`](../pkg/fsdriver/chains.go) | 在相同地址空间内，枚举没有可信父索引的区间页。按全段交集判断冲突，显式区分空洞、未写入与推测 | [仓库外示例](../examples/chains/chains_test.go) |
| `InitialVerifier` | [`usage.InitialVerifier`](../pkg/usage/initial.go) | 为有独立摘要的检查单独证明格式化后的初始状态和当前占用 | [仓库外示例](../examples/initial/initial_test.go) |
| `VerifyInitial` | [`usage.VerifyInitial`](../pkg/usage/initial.go) | 固定卷身份、成员和版本，逐段核对旧地址的完整空闲覆盖 | [仓库外示例](../examples/initial/initial_test.go) |
| `Targeted` | [`fsdriver.Targeted`](../pkg/fsdriver/target.go) | 为指定对象、代次、长度与完整摘要寻找候选，交付前独立复核 | [仓库外示例](../examples/targeted/targeted_test.go) |
| `Provisional` | [`usage.InitialMap.Provisional`](../pkg/usage/initial.go) | 仅把当前可读范围投影为待核验片段。即使全长可读，历史仍为未知 | [仓库外示例](../examples/initial/initial_test.go) |
| `WholeUnitHistory` | [`usage.WholeUnitHistory`](../pkg/usage/reformatted.go) | 按实际簇原点保护历史文件的整个分配区间，保留普通历史查询的逻辑长度 | [仓库外示例](../examples/reformatted/reformatted_test.go) |
| `PreparePrior` | [`usage.PreparePrior`](../pkg/usage/prior_map.go) | 一次核对新卷占用和留存历史，供同一旧卷的多个文件按物理区间查询。空闲区仍须独立核实正文 | [仓库外示例](../examples/reformatted/reformatted_test.go) |
| `AllocationOrigin` | [`usage.AllocationOrigin`](../pkg/usage/provider.go) | 数据簇未从卷首等距排列时声明首簇偏移，供空闲雕刻排除已认领的整个尾簇 | [错位簇及六种文件系统](../test/freecarves.py) |
| `PaddingProvider` | [`usage.PaddingProvider`](../pkg/usage/prior_map.go) | 单独标明已验证的对齐保留区。仅供核对带完整校验的旧元数据，不开放普通数据读出 | [exFAT 与旧内联文件](../test/oldorphans.py) |
| `Reformatted` | [`usage.Reformatted`](../pkg/usage/reformatted.go) | 旧卷恢复方法显式绑定现卷占用与历史驱动，独立校验内容 | [仓库外示例](../examples/reformatted/reformatted_test.go) |
| `PriorLayout` | [`fsdriver.PriorLayout`](../pkg/fsdriver/prior.go) | 仅为指定方法传入旧块长、单件上限和候选数。历史推断独立于当前参数 | [仓库外示例](../examples/prior/prior_test.go) |
| `WalkPages` | [`fsdriver.WalkPages`](../pkg/fsdriver/pages.go) | 一次顺序读取，按历史起点对齐多种页长。缺一个字节就不把该页报告为完整命中 | [仓库外示例](../examples/pages/pages_test.go) |
| `filecheck.Scan` | [`filecheck.Scan`](../pkg/filecheck/scan.go) | 在单一逻辑视图上检查明确指定的格式。结果不提供新目录、版本或交付授权 | [仓库外示例](../examples/streams/streams_test.go) |
| `NewXXH64` | [`fsdriver.NewXXH64`](../pkg/fsdriver/xxh64.go) | 分段计算 XXH64，格式层选择种子、覆盖范围及存储字节序 | [仓库外示例](../examples/checksums/xxh64_test.go) |
| `LocatingDriver` | [`fsdriver.LocatingDriver`](../pkg/fsdriver/driver.go) | 同一驱动提供固定特征、定位及精确切片上的二次探测 | [仓库外示例](../examples/locator/locator_test.go) |
| `CheckLocator` | [`fsdrivertest.CheckLocator`](../pkg/fsdrivertest/locator.go) | 用已知起点、长度、前后缀及反例独立验收定位 | [仓库外示例](../examples/locator/locator_test.go) |
| `ObjectList` | [`fsdriver.ObjectList`](../pkg/fsdriver/objectlist.go) | 有界目录清单的分页、独立批次和跨进程续扫 | [仓库外示例](../examples/objectlist/objectlist_test.go) |
| `CRC16IBM` | [`fsdriver.CRC16IBM`](../pkg/fsdriver/crc16.go) | 低位先入的 0x8005，格式负责初值和跳过的字段 | [仓库外示例](../examples/checksums/crc16_test.go) |
| `CRC16ITU` | [`fsdriver.CRC16ITU`](../pkg/fsdriver/crc16.go) | 高位先入的 0x1021，描述符正文独立校验 | [仓库外示例](../examples/checksums/crc16_test.go) |
| `IndexCRC32` | [`fsdriver.IndexCRC32`](../pkg/fsdriver/crc.go) | 一次读取重合的候选范围，核对有界的 CRC32 或 CRC32C，不跨缺口推断 | [仓库外示例](../examples/checksums/crc_test.go) |
| `MemberDigest` | [`dre.MemberDigest`](../pkg/dre/dre.go) | 在探测前核对已获准的逻辑输入。只对有独立采集摘要的成员启用 | [仓库外示例](../examples/pairfs/pairfs_test.go) |
| `MultiDevice` | [`fsdriver.MultiDevice`](../pkg/fsdriver/driver.go) | 同一驱动消费角色、版本和缺失状态各异的成员 | [仓库外示例](../examples/pairfs/pairfs_test.go) |
| `OpenGraph` | [`layout.OpenGraph`](../pkg/layout/graph.go) | 已授权来源先重组为只读卷。挂载路径或磁盘声明不得增添来源 | [仓库外示例](../examples/trace/trace_test.go) |
| `Truncated` | [`fsdriver.Volume.Truncated`](../pkg/fsdriver/truncated.go) | [截短视图](TRUNCATED.md)按实际可读前段切分，不允许把卷尾缺口作为零 | [仓库外示例](../examples/truncated/truncated_test.go) |
| `Replay` | [`fsdriver.Volume.Replay`](../pkg/fsdriver/replay.go) | [只读回放](REPLAY.md)将已裁决的写入合并到临时视图，导出时还原到原始授权成员 | [仓库外示例](../examples/replay/replay_test.go) |
| `MapSections` | [`fsdriver.Volume.MapSections`](../pkg/fsdriver/sections.go) | 切片、分段、条带和非零地址原点。驱动确定几何 | [仓库外示例](../examples/sections/sections_test.go) |
| `SliceEncoded` | [`fsdriver.SliceEncoded`](../pkg/fsdriver/encoded.go) | 从多个物理区间裁出完整独立压缩流，保留跨成员来源与顺序 | [仓库外示例](../examples/units/lzo1x_test.go) |
| `SliceRun` | [`fsdriver.SliceRun`](../pkg/fsdriver/slice.go) | 按文件绝对区间裁切普通、压缩、空洞和未知段，保留完整压缩输入 | [仓库外示例](../examples/ranges/ranges_test.go) |
| `ResolveRanges` | [`history.ResolveRanges`](../pkg/history/ranges.go) | 多代局部写入与截断。仅在同一对象、同一时间轴且已认证顺序内使用 | [仓库外示例](../examples/ranges/ranges_test.go) |
| `JoinParts` | [`fsdriver.JoinParts`](../pkg/fsdriver/parts.go) | 按对象、版本、流、来源和位置拼接跨记录映射。段长与归属须有独立依据 | [仓库外示例](../examples/parts/parts_test.go) |
| `ReadPointer` | [`history.ReadPointer`](../pkg/history/pointer.go) | 检查点约束的分层副本与多段区间。先验证完整读取方案，每段和整体各自校验 | [仓库外示例](../examples/pointers/pointers_test.go) |
| `ReadReplicas` | [`fsdriver.Volume.ReadReplicas`](../pkg/fsdriver/replicas.go) | 逐份核对同一单元的副本，分歧没有通过多数表决解决 | [仓库外示例](../examples/replicas/replicas_test.go) |
| `WalkGuard` | [`fsdriver.WalkGuard`](../pkg/fsdriver/driver.go) | 循环检测和节点预算。指针宽度及终止标记留给格式 | [远端用例](../test/historical.py) |
| `Tree` | [`btree.Tree`](../pkg/btree/tree.go) | 按下界分隔的复合键树，可按键查找。上界或前缀压缩键需适配 | [仓库外示例](../examples/trees/trees_test.go) |
| `Linked` | [`btree.Linked`](../pkg/btree/linked.go) | 将双向叶链、每层相邻节点、根索引与精确下界交叉验证。可按盘面枚举，名字比较另验 | [仓库外示例](../examples/linked/linked_test.go) |
| `Table` | [`cluster.Table`](../pkg/cluster/table.go) | 1 至 64 位定宽值的局部读取及缺字节隔离 | [仓库外示例](../examples/chain/chain_test.go) |
| `Bitmap` | [`cluster.Bitmap`](../pkg/cluster/bitmap.go) | 完整位图按字节序和位序合并连续区间，位含义留给驱动 | [仓库外示例](../examples/bitmap/bitmap_test.go) |
| `PairTable` | [`cluster.PairTable`](../pkg/cluster/pair.go) | 借选择位在成对页中选定历史时点的一页 | [远端用例](../test/f2fs.py) |
| `Grid` | [`cluster.Grid`](../pkg/cluster/chain.go) | 受界簇链、续段、有效长度与已初始化范围 | [仓库外示例](../examples/chain/chain_test.go) |
| `ExtractBits` | [`cluster.ExtractBits`](../pkg/cluster/table.go) | 在已读记录内按位提取 1 至 64 位的字段，不越过已知字节界限 | [仓库外示例](../examples/chunks/packed_test.go) |
| `MapChunks` | [`cluster.MapChunks`](../pkg/cluster/chunks.go) | 设备编号到成员的显式绑定、定长逻辑块、重复引用和不满整块的尾部 | [仓库外示例](../examples/chunks/chunks_test.go) |
| `NewBlocks` | [`flash.NewBlocks`](../pkg/flash/blocks.go) | 按稀疏逻辑块号查候选和已选地址，隔离冲突、缺块和短尾块 | [仓库外示例](../examples/flash/blocks_test.go) |
| `NewPages` | [`flash.NewPages`](../pkg/flash/pages.go) | 页主区和带外区、坏块、纠错标签与原始地址 | [仓库外示例](../examples/flash/flash_test.go) |
| `Choose` | [`flash.Choose`](../pkg/flash/choose.go) | 在同一逻辑位置的不同版本中选择归属，区分未完成的搬移与不可读更新 | [仓库外示例](../examples/flash/flash_test.go) |
| `NewCut` | [`history.NewCut`](../pkg/history/cut.go) | 核对完整同步记录、槽位身份、日志窗口和跨节点依赖 | [仓库外示例](../examples/cut/cut_test.go) |
| `ResolveCut` | [`history.ResolveCut`](../pkg/history/cut.go) | 保留多个无法比较的结果，拒绝从不同的局部序号推断全局顺序 | [仓库外示例](../examples/cut/cut_test.go) |
| `NewLineage` | [`history.NewLineage`](../pkg/history/lineage.go) | 独立存储域和固定时点组成的快照父链，拒绝循环、重复或过深 | [仓库外示例](../examples/lineage/lineage_test.go) |
| `Inherit` | [`history.Inherit`](../pkg/history/lineage.go) | 本层证实无记录后才查父层，保留路径与终止原因 | [仓库外示例](../examples/lineage/lineage_test.go) |
| `Select` | [`history.Select`](../pkg/history/checkpoint.go) | 依据校验和代次选根。调用方提供可比的序号及一致性检查 | [仓库外示例](../examples/checkpoints/checkpoints_test.go) |
| `NewObjectMap` | [`history.NewObjectMap`](../pkg/history/objects.go) | 检查点内区分直接块、逐代虚拟对象和临时对象，按成员界限与生命周期解析地址 | [仓库外示例](../examples/objects/objects_test.go) |
| `history.Index` | [`history.Index`](../pkg/history/index.go) | 固定时点按键取值，区分撤销、缺失和冲突 | [仓库外示例](../examples/history/history_test.go) |
| `NewRing` | [`history.NewRing`](../pkg/history/ring.go) | 连续日志窗口、物理位置和回卷。跨节点顺序须另证 | [远端用例](../test/journalring.py) |
| `Buffer` | [`history.Buffer`](../pkg/history/buffer.go) | 一笔提交内的部分元数据页，未记录区域保持未知 | [仓库外示例](../examples/buffer/buffer_test.go) |
| `FindOverlaps` | [`usage.FindOverlaps`](../pkg/usage/overlap.go) | 同一时点分成员检查物理区间是否互相占用。精确共享要有独立依据，每个冲突至少给出一处见证 | [仓库外示例](../examples/claims/claims_test.go) |
| `usage.Index` | [`usage.Index`](../pkg/usage/index.go) | 当前分配、共同拥有、后来认领或写入按成员和时间线隔离 | [仓库外示例](../examples/allocation/allocation_test.go) |
| `Unit` | [`fsdriver.Unit`](../pkg/fsdriver/driver.go) | 变换输入、逻辑切片、缺口传播和解码上限。只支持已实现的算法 | [仓库外示例](../examples/units/units_test.go) |
| `PageReader` | [`fsdriver.PageReader`](../pkg/fsdriver/metadata.go) | 核实压缩后的元数据页，再按范围访问和缓存 | [仓库外示例](../examples/metadata/metadata_test.go) |
| `Manifest` | [`inventory.Manifest`](../pkg/inventory/inventory.go) | 离线对象的原始键、池、版本和独立校验单元。先核实采集来源和时间点 | [仓库外示例](../examples/inventory/inventory_test.go) |
| `Stripe` | [`inventory.Stripe`](../pkg/inventory/stripe.go) | 轮转至对象集合内的区间，不推导磁盘位置或存储服务地址 | [仓库外示例](../examples/inventory/inventory_test.go) |
| `NewOrder` | [`names.NewOrder`](../pkg/names/order.go) | 按指定的字节或 UTF-16 权重表产生比较键，未知权重不作结论。比较相等与授权分开 | [仓库外示例](../examples/order/order_test.go) |
| `Path` | [`names.Path`](../pkg/names/path.go) | 保留原始分量和显示名。准确卷内等价规则需由驱动提供 | [仓库外示例](../examples/names/names_test.go) |
| `Key` | [`fsdriver.Key`](../pkg/fsdriver/driver.go) | 卷、树、快照、对象、代次和流共同标识一个文件版本 | [远端用例](../test/selectfiles.py) |
| `BindDirectoryMoves` | [`namespace.BindDirectoryMoves`](../pkg/namespace/redirect.go) | 受信上层的一次目录改名，核对来源目录、旧名遮蔽和元数据引用，保留原始路径 | [仓库外示例](../examples/overlay/redirect_test.go) |
| `Bind` | [`namespace.Bind`](../pkg/namespace/bind.go) | 将合并目录中的可见引用绑定到已有内容对象，避免扩大授权 | [仓库外示例](../examples/overlay/overlay_test.go) |
| `FragmentObject` | [`fsdriver.FragmentObject`](../pkg/fsdriver/fragment.go) | 原长不明时保存可交付片段和原始偏移，不猜完整文件 | [仓库外示例](../examples/fragments/fragments_test.go) |

## 逐项对应

“专有工作或前置资料”描述格式自己的责任，可能只完成一部分。“样本驱动”链接到测试，横线表示尚无对应的端到端验收。`需输入` 项仅在取得合适输入后才能讨论表中方法的使用。

| 输入 | 优先复用 | 专有工作或前置资料 | 样本驱动 |
| --- | --- | --- | --- |
| ext2、ext3、ext4 | `DirectoryParentInspector` `DirectoryInspector` `DirectoryHistorian` `DirectoryFileHistorian` `Replay` `LocatingDriver` `CheckLocator` `CRC16IBM` `PreparedDriver` `CheckGeometry` `BackupProber` `SurveyBackups` `Targeted` `InitialVerifier` `VerifyInitial` `Provisional` `Reformatted` `PreparePrior` `BlockProber` `BlockFormatProber` `PriorChains` `WalkChains` `PriorLayout` `WalkPages` `filecheck.Scan` `WalkGuard` `usage.Index` `NewRing` `history.Index` `FragmentObject` `MultiDevice` | 块组、extent 与间接页、JBD2 等 | [`ext4`](../test/ext4.py) |
| XFS | `DirectoryParentInspector` `UntrackedDirectoryMethod` `DirectoryInspectionMethod` `ForDirectoryInspection` `DirectorySlot` `Truncated` `BackupProber` `SurveyBackups` `PreparedDriver` `Replay` `InitialVerifier` `VerifyInitial` `Provisional` `LocatingDriver` `CheckLocator` `CheckGeometry` `WalkChains` `WalkPages` `filecheck.Scan` `MultiDevice` `MemberDigest` `Bitmap` `Buffer` `usage.Index` `FragmentObject` | 分配组、外置日志和传统实时区，按成员分开归属 | [`xfs`](../test/xfs.py) |
| NTFS | `Replay` `LocatingDriver` `CheckLocator` `WalkPages` `filecheck.Scan` `JoinParts` `Key` `Path` `Table` `usage.Index` `Unit` | MFT、属性、流、更新序列和压缩单元 | [`ntfs`](../test/ntfs.py) |
| FAT12 / FAT16 / FAT32、VFAT | `AllocationOrigin` `WholeUnitHistory` `Grid` `Table` `Path` `usage.Index` | FAT12 跨字节、长短名字、链终止和副本裁决 | [`fat`](../test/fat.py) |
| exFAT | `AllocationOrigin` `PaddingProvider` `CheckGeometry` `Grid` `Table` `Path` `NewOrder` `usage.Index` | 校验目录项组、连续分配和有效长度 | [`exfat`](../test/fat.py) |
| ReFS | `OpenGraph` `ReadReplicas` `Key` | 版本化页规格及可靠样本 | — |
| HFS+ / HFSX | `WalkChains` `NewOrder` `FindOverlaps` `Linked` `JoinParts` `Path` `Tree` `Key` `Table` | 卷内比较规则、溢出树、数据叉和资源叉 | [`hfsplus`](../test/hfsplus.py) |
| UFS1 / UFS2、FFS | `WalkGuard` `Bitmap` `Key` | 按版本和字节序读取块组及多级间接地址 | — |
| JFS | `Tree` `WalkGuard` `MapSections` | 判别键方向后解析目录和范围树 | — |
| ReiserFS | `Tree` `WalkGuard` `Key` | 树项、外部块与尾部重叠处理 | — |
| MINIX | `Table` `WalkGuard` | 区域号、间接地址和格式代别 | — |
| Btrfs 磁盘格式 | `LocatingDriver` `CheckLocator` `NewXXH64` `SliceEncoded` `CheckGeometry` `WalkPages` `filecheck.Scan` `IndexCRC32` `MultiDevice` `Select` `Tree` `Key` `ReadReplicas` `Unit` | 超级块与系统块组自举、子卷及 CRC32C、XXH64、SHA-256 校验 | [`btrfs`](../test/btrfsset.py) |
| OpenZFS | `MultiDevice` `Select` `Key` `ReadPointer` `ReadReplicas` `PageReader` | 可嵌套块指针副本、vdev、RAID-Z 与对象集 | — |
| APFS | `WalkPages` `MultiDevice` `Select` `NewObjectMap` `history.Index` `Key` `Path` | 容器事务、对象映射、快照及卷内命名比较 | — |
| NILFS2 | `Select` `NewObjectMap` `history.Index` `NewRing` | 固定段的虚实地址、提交和回放分支 | — |
| VMFS | `MultiDevice` `MapSections` `OpenGraph` | 数据存储的受证实版本及来宾镜像清单 | — |
| VxFS | `Key` `MapSections` | 匹配盘面代别的格式资料与样本 | — |
| F2FS | `WalkPages` `IndexCRC32` `Select` `PairTable` `Table` `WalkGuard` | 检查点内的地址表、段有效位和摘要 | [`f2fs`](../test/f2fs.py) |
| UBIFS / UBI | `NewPages` `Choose` `NewBlocks` `ResolveRanges` `history.Index` `MapSections` `PageReader` | [UBI 卷](UBI.md)之后仍要解析 UBIFS 日志、索引与压缩节点 | — |
| JFFS2 | `ObjectList` `IndexCRC32` `NewPages` `ResolveRanges` `SliceRun` `Unit` `Key` | 节点和目录校验、压缩标记、版本排序 | [`jffs2`](../test/jffs2.py) |
| YAFFS2 | `NewPages` `Choose` `NewBlocks` `ResolveRanges` `history.Index` `Key` `FragmentObject` | 页数据与带外标签、块状态及对象版本 | — |
| EROFS | `ObjectList` `MultiDevice` `MapChunks` `ExtractBits` `FindOverlaps` `Unit` `PageReader` | 数据簇索引、外部设备顺序和合法重复引用 | [`erofs`](../test/erofs.py) |
| SquashFS | `filecheck.Scan` `Unit` `PageReader` `WalkGuard` | 压缩元数据、内嵌目录与共享尾片 | [`squashfs`](../test/squashfs.py) |
| CramFS | `ObjectList` `Unit` `IndexCRC32` `WalkGuard` `Path` `FindOverlaps` | 整卷校验、逐页终点、空洞、原始页和压缩页 | [`cramfs`](../test/cramfs.py) |
| ISO 9660 | `LocatingDriver` `CheckLocator` `ObjectList` `filecheck.Scan` `FindOverlaps` `JoinParts` `WalkGuard` `Key` `Path` | 两种字节序、多段文件、三种目录来源。多会话待补 | [`iso9660`](../test/iso9660.py) |
| UDF | `ObjectList` `CRC16ITU` `Bitmap` `FindOverlaps` `Key` `Path` | 主备描述符、物理分区和目录。虚拟表与备用块待补 | [`udf`](../test/udf.py) |
| ROMFS | `LocatingDriver` `CheckLocator` `ObjectList` `WalkGuard` `FindOverlaps` `Path` `Key` | 前缀和头部校验、对齐、目录循环和硬链接解析 | [`romfs`](../test/romfs.py) |
| QNX6 | `Select` `Table` `WalkGuard` `Path` | 两个根各自的地址树和长名字表 | — |
| ZoneFS | `MapSections` `Key` | 区域类型、可用容量与固定写指针 | — |
| OverlayFS | `ObjectList` `BindDirectoryMoves` `filecheck.Scan` `MultiDevice` `Bind` `Path` `Key` | 合并层、删除遮蔽、元数据与下层正文的绑定、来源未决的名字 | [`overlay`](../test/overlay.py) |
| OCI 镜像层 | `ObjectList` `Bind` `Path` `Key` | 归档目录边界、变更顺序与删除标记 | [`overlay`](../test/oci.py) |
| eCryptfs | `Key` `Path` | 已授权可读的内容和可信的名字关联 | — |
| GFS2 | `NewCut` `ResolveCut` `MultiDevice` `NewRing` `history.Index` | 多份日志与跨节点可证明时点 | — |
| OCFS2 | `NewCut` `ResolveCut` `MultiDevice` `NewRing` `history.Index` | 槽位、节点和按卷时点关联的日志 | — |
| Windows CSV | `OpenGraph` `MemberDigest` | 已冻结集群卷及后端格式 | — |
| CephFS | `Manifest` `Stripe` `Key` `MapSections` `ReadReplicas` | 命名空间时点、池、条带和不可变对象集合 | — |
| HDFS | `Manifest` `Key` `history.Index` `ReadReplicas` `FragmentObject` | 命名空间检查点、事务、块清单和代次 | — |
| Lustre | `Manifest` `Stripe` `Key` `MapSections` `MultiDevice` | 元数据目标、对象目标及匹配的条带清单 | — |
| GlusterFS | `Manifest` `Key` `Path` `ReadReplicas` | 卷布局、节点副本和可核对的冲突信息 | — |
| BeeGFS | `Manifest` `Stripe` `Key` `MapSections` `MultiDevice` | 文件级条带配置和目标块清单 | — |
| Ceph RBD | `Manifest` `Stripe` `NewLineage` `Inherit` `OpenGraph` `MapSections` `Key` | 可读快照、父链和覆盖区间 | — |
| S3 对象版本 | `Manifest` `Key` `history.Index` `Path` | 版本化对象集合、删除标记和原始键 | — |
| NFS | `Key` `Path` `MemberDigest` | 共享范围内已有快照或后端卷 | — |
| SMB | `Key` `Path` `MemberDigest` | 历史视图、命名流和后端卷 | — |
| 9P | `Key` `Path` | 导出的共享对象与后端关联 | — |
| FUSE | `OpenGraph` `Key` | 具体用户态后端、只读映像或版本导出 | — |
| tmpfs | `Key` `Path` | 已有快照中的内容，需划清采集边界 | — |
| procfs | `Key` | 仅保留已采集且有时点的记录 | — |
| Classic HFS | `Key` `Path` `NewOrder` `Linked` `Tree` | 旧字符编码、目录、溢出范围与资源叉 | — |
| bcachefs | `NewLineage` `Inherit` `Tree` `history.Index` `ReadReplicas` | 快照祖先的键遮蔽和代次查找 | — |
| HAMMER2 | `NewLineage` `Key` `WalkGuard` `ReadReplicas` | 专有块引用、伪文件系统根与克隆关系 | — |
| BeFS | `MapSections` `WalkGuard` `Path` | 流与分配组、双重间接块和目录键 | — |
| OMFS | `WalkGuard` `MapSections` | 表尾、续表偏移、目录链和一致性验证 | — |
| virtio-fs | `Key` `Path` | 有明确版本的主机端导出或后端卷 | — |
| DAX | `MemberDigest` `OpenGraph` | 具有持久性证据的一致镜像，再选择盘面驱动 | — |
| HPFS | `Tree` `WalkGuard` `NewOrder` `MapSections` | 目录和分配树需验证自己的键界限和节点身份 | — |
| QNX4 | `WalkGuard` `MapSections` `JoinParts` | 扩展块签名、链接身份和字段界限。不能套用 QNX6 的根选择 | — |
| System V / Xenix | `ExtractBits` `WalkGuard` `MapSections` | 每种卷头、地址表示和目录规则分别确认 | — |
| SCO BFS | `Table` `MapSections` `FindOverlaps` | 连续区间和目录边界。不可与 BeFS 混用 | — |
| Acorn ADFS | `ExtractBits` `MapSections` `WalkGuard` `Path` | 盘面变体、分配图、碎片号和目录校验 | — |
| Amiga OFS / FFS | `WalkGuard` `MapSections` `NewOrder` `Path` | 数据块有效范围、块校验和旧式名字。与 BSD FFS 区分 | — |
| littlefs | `Select` `history.Index` `WalkGuard` `ExtractBits` `ResolveRanges` | 专有提交链、目录搬移与从尾部回查的 CTZ 寻址 | — |
| SPIFFS | `NewPages` `NewBlocks` `ExtractBits` `Path` | 页和块几何、对象索引、失效标记。不能假设有真实目录 | — |
| NetWare 传统卷 / NWFS | `MultiDevice` `MapSections` `Table` `Path` | 需要一致的卷段顺序、对应版本的盘面规则和目录证据 | — |
| Novell NSS | `MultiDevice` `OpenGraph` `Select` `Key` | 需明确池和卷的元数据、成员、版本和专有结构，不与 NWFS 混用 | — |
| IBM Storage Scale / GPFS | `MultiDevice` `NewCut` `Manifest` `ReadReplicas` | 需一致集群配置、描述符和匹配的元数据及数据视图，节点数不能作为独立副本数 | — |
| ONTAP / WAFL | `Select` `NewLineage` `Inherit` `Key` | 需已授权的快照导出或明确的专有布局和成员证据 | — |
| JuiceFS | `Manifest` `ResolveRanges` `Key` `SliceRun` | 需同一时点元数据、分段关联和对象清单。压缩或其他变换另验 | — |
| OrangeFS | `Manifest` `Stripe` `Key` | 需目录、句柄、分布函数与服务器对象的离线导出 | — |
| AFS | `Key` `MemberDigest` `Manifest` | 需卷导出或有版本和覆盖范围的缓存清单 | — |
| Coda | `Manifest` `Key` `history.Index` | 需相同时间范围的缓存证据和文件身份，分支待人工核实 | — |
| LTFS | `Select` `JoinParts` `MapSections` `Key` | 需保留磁带分区、块号和记录边界的离线采集及有效索引 | — |
| AUFS | `Bind` `Path` `Key` | 需要分支清单和本格式标记，不能直接套用 OverlayFS 或 OCI 的解码器 | — |
| Android sdcardfs 与共享存储 | `Bind` `Path` `Key` | 需已授权的用户、视图与后端对应关系。底层可见时另走实际文件系统 | — |
| MinIO 对象存储 | `Manifest` `Key` `ReadPointer` | 需各版对象的布局、足量同代分片和完整性依据。仍需专有纠删码实现 | — |

## 如何维护

1. 在[兼容性矩阵](FILESYSTEMS.md)增加格式资料与反例，在本表增加同名输入、方法和工作范围。需要复用的新方法先给出公开 API 和样本。
2. 新增注册驱动或声明时运行其专有恢复用例。使用独立原件或系统工具交叉核对，列出缺口和未验范围。列入样本时提供实际进入回归的脚本。仅凭卷头识别不足以升级。
3. 在指定远端运行 `go test ./internal/driver`、`DRE_REMOTE_LAB=1 scripts/verify.sh` 和 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 scripts/verify-filesystems.sh`。检查覆盖公开符号、接口引用、样本脚本、注册表和输入清单的一致性。文档检查不替代实际恢复试验。
