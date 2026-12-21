# 从常见文件系统倒推恢复接口

首版仍按 [路线图](ROADMAP.md) 交付 ext4、XFS、NTFS、雕刻和约定的卷重组。本表用于检验接口能否容纳后续驱动。列入表内只代表做过设计评审。实现、样本、限制和平台验证以 [进度与证据](../STATUS.md) 为准。对于没有足够公开磁盘规格的产品，只列可观察能力与输入需求。

## 接入判断

1. 已有逻辑卷，能用现有内容区间、名字和版本描述文件时，新增文件系统驱动、注册项与测试即可。
2. 需要额外成员、历史根、外部日志或特别编码时，先检查来源、视图与内容变换接口。缺少的通用能力只实现一次，私有盘面结构留在驱动。
3. 多个目录叠加成一个命名空间时，上层以目录树和对象引用为输入。下层文件系统仍负责定位字节。
4. 只有远程共享、API 或内存对象时，先确认可用证据。能枚举当前文件不代表能读取删除空间。
5. 格式雕刻只消费字节视图。即使识别并校验出正文，也不能据此恢复目录、用户或快照归属。

## 框架需要提供的基础方法

| 责任 | 公共能力与约束 | 驱动提供 |
| --- | --- | --- |
| 来源集合 | 为每个成员绑定身份、角色、版本、授权范围与已知缺口。可选[逻辑成员摘要](MEMBER_CHECKS.md)。成员顺序不能替代身份 | 卷号、成员号、外部日志、实时区、元数据设备的核对规则 |
| 只读视图 | 范围切片、重定位、非对齐读、精确元数据读取、流式读取、缺段传递。长读可取消 | 定位超级块，按磁盘格式解码。缺失字节不得当作零值字段 |
| 地址计算 | 字节序、受检加乘、块到字节、界限、环检测、遍历深度和访问上限，[下界分隔树点查与缺页隔离](../pkg/btree/tree.go) | FAT 链、间接指针、extent、B 树、跳表与分配组的键和值 |
| 内容映射 | 逻辑区间连续、有序且无重叠。支持碎片、元数据内嵌、明确定义的零、缺失、读错、共享、镜像和重建依据 | 文件实际长度、初始化长度、块所有权、空洞和复用判断 |
| [变换单元](UNITS.md) | 对压缩、纠删或经授权可读的加密层记录输入依赖、算法和输出范围。缺输入则标受影响的整个解码单元。限制内存、解码字节和递归层数 | 编码参数、校验域、字典及块边界。缺少可用密钥时报告不可读，不猜测凭据 |
| 一致性及版本 | 来源版本、卷、树根、快照、对象号、代次、流分别记账。回放只构造新视图。[传统快照](verification/M4-lvm.md) 已验证同号文件跨版本分离 | 提交、撤销、校验、写时复制根选择和事务顺序 |
| 路径与命名空间 | 原始名字与显示名分开，多个父引用、硬链接、别名、层级遮蔽和可见性单列。内容、元数据、名字各自有来源 | 编码、大小写、规范化、父代次、目录删除标志、重定向及可见性规则 |
| 分配与复用 | [按视图查询当前占用和历次认领](verification/M3-usage.md)，区分共享、重新分配与已确认写入。可将[新卷证据投影到旧文件](ALLOCATION.md)。当前空闲不能证明从未复用 | 位图、空间树、分配日志、时间线和对象身份 |
| 恢复决策 | 将内容完整性、名称确信度、版本、当前分配和交付范围分开。限制目录时要求有可信祖先链 | 证据、冲突、失败原因。驱动不可自行批准、命名宿主路径或导出 |
| 调度与续跑 | 按来源限流，按驱动存识别结果、遍历游标和未处理范围，绑定版本，统一去重、重放和回执 | 有界探测、可重放批次、稳定对象标识与可诊断的不支持特性 |

**实现边界。** 当前只读视图、缺口、已知零、区间映射、范围、预算、格式驱动、断点和交付已有普通文件验证。[多来源授权和范围追溯](STORAGE.md) 已覆盖切片、顺序拼接、给定条带及驱动独立读取成员。共用物理卷的基础 LV 先验证[卷组版本和不重叠范围](verification/M4-graph.md)，驱动只接收授权的逻辑成员。[分段地址表](../examples/sections/sections_test.go) 可描述非零逻辑起点、共享引用、稀疏区间、成员不足及各段条带宽度变化。[Linux MD](MD.md) 在支持的布局下提供镜像核对和校验重建。[精简卷实验](verification/M4-lvm.md)已区分当前读值、历史内容、已释放和映射未知。完整事务回放、编码转换、分布式一致性和容器语义需分别落地。接口若不能表达数据来源，就保留证据并暂停交付。不得伪造连续物理地址绕过限制。

## 先确认本次构建能做什么

`dre capabilities --details` 只读进程内注册表，不打开镜像。Go 调用方可用 `dre.Describe()` 或 `eng.Describe()`，后者包含该实例注册的第三方驱动。默认 `dre capabilities` 保留原有简表。每行列出驱动声明的可选动作，对应公开样本的边界。可交付性还要由镜像探测、分配依据、版本和本次授权决定。

| 驱动 | 版本 | 类别 | 声明与接口 | 已验边界 |
| --- | --- | --- | --- | --- |
| `lucene` | `recovery/5` | carver | — | [按格式复核](verification/M1.md)，不证明原路径 |
| `gzip` | `recovery/5` | carver | — | [流和预算](verification/M2-carving.md)，不等于文件系统压缩 |
| `btrfs` | `6` | filesystem | live multi_device retained_snapshots zlib | [已提交树、子卷和可达快照](verification/BT-btrfs.md)，未检索释放的旧根 |
| `exfat` | `2` | filesystem | allocation allocation_history live deleted | [exFAT 引导区、连续和链式分配](verification/FS-fat.md)。不回放事务 |
| `ext4` | `10` | filesystem | multi_device allocation allocation_history live deleted locate aggressive journal normal orphan | [inode、目录、小样本内部日志](verification/M2-ext4.md)、[孤儿名单](verification/M3-orphan.md)和[历史索引页](verification/M3-history.md)、[孤立叶](verification/M3-fragments.md)和[外部日志及小目录历史名](verification/M3-extjournal.md) |
| `f2fs` | `1` | filesystem | live | [4 KiB 单成员、干净检查点](verification/FS-f2fs.md)，尚无删除和非正常关机回放 |
| `fat` | `2` | filesystem | allocation allocation_history live deleted | [FAT12/16/32 与 VFAT](verification/FS-fat.md)，已清除后继只记推测。独立历史查询限干净、双表一致的 FAT32 |
| `ntfs` | `4` | filesystem | allocation allocation_history live deleted locate lznt1 | [单记录与数据流](verification/M2-ntfs.md)，尚未拼接属性列表 |
| `overlay` | `2` | filesystem | live multi_device merged_namespace | [授权目录层](OVERLAY.md)，不单独恢复下层被删除的文件 |
| `squashfs` | `1` | filesystem | live zlib | [4.0 的目录、块表与共享尾片](verification/SQ-squashfs.md)，限 gzip 和明文块 |
| `xfs` | `6` | filesystem | allocation allocation_history live deleted locate multi_device residue residue-trim standard | [V5、内部日志和共享段](verification/M2-xfs.md)及[外部日志、传统实时区、目录与分片](verification/M3-xfs-devices.md) |

- `allocation` 由 [usage.Provider](ALLOCATION.md) 接口声明，用 `--driver 名称 --inspect-allocation 起点:长度` 查询当前成员内的字节范围。`allocation_history` 需另外实现 `usage.Historian`。两者均不交付文件。
- `locate` 和 `multi_device` 分别从 `Locator`、`MultiDevice` 接口判断。前者允许在无分区表时查找卷起点，后者允许驱动声明独立成员需求。任一驱动仍可在允许的已重组逻辑卷上工作。
- `features` 来自可选的 [Describer](../pkg/fsdriver/features.go)。缺省表示未声明。`deleted` 表示有直接删除记录处理能力。`retained_snapshots` 表示可读保留版本，启用 `--include-live` 才能交付其当前可见对象。`merged_namespace` 表示能重建合并后的名字空间。`codecs` 仅列出该驱动会用的文件内容解码器。
- [远端校验脚本](../test/capabilities.py) 对照真实二进制的名称、版本、类型、方法及解码器，逐项检查开发文档。本表同步到构建的声明。[各项验证](../STATUS.md)另列成功样本及失败边界。未列为内建驱动的格式不得自动选中。

## 开发者按输入选接口

| 要解决的问题 | 复用入口 | 专有模块须交付的依据 |
| --- | --- | --- |
| 普通镜像、逻辑卷或带缺口的成员 | [Volume、Member、Exact、Block](../pkg/fsdriver/driver.go)，[存储图与来源](verification/M4-graph.md) | 几何边界和来源版本，明确盘面相对地址属于哪个成员 |
| 多设备、自举块组或分段映射 | [独立成员](../examples/pairfs/pairfs.go)，[地址表](../examples/sections/sections_test.go)、[逐单元选择副本](REPLICAS.md) | 成员 UUID、角色、代次和副本选择，不能把 Btrfs/ZFS 的冗余一律当作 MD |
| 磁盘树、对象图或历史索引 | [复合键树](../pkg/btree/tree.go)、[按提交查页](verification/M3-history.md)、[读取页内片段](../examples/buffer/buffer_test.go)、[选择检查点](CHECKPOINTS.md)、[日志环](../pkg/history/ring.go)、`WalkGuard`、`FileKey` | 核实键序、节点所有者、事务根。只有键区间规则一致时才套用现有树遍历 |
| 位表与簇链 | [cluster.Table、PairTable、Bitmap.Walk、Grid.Walk、Grid.Map](CLUSTER.md) | 给出表宽、位序、终止条件、多个副本裁决和有效长度 |
| 位图、重新分配和历史写入 | [usage.Index](../pkg/usage/index.go)，[分段限制](../pkg/usage/restrict.go) | 按版本给出当前占用和过去写入。缺证据时禁用历史填补 |
| 碎片、空洞、尾片段、压缩单元 | [文件映射](../pkg/fsdriver/driver.go)、[原长未知的窗口](../pkg/fsdriver/fragment.go)、[解码预算、元数据和来源](UNITS.md) | 区分分配量、实际写入量、解码量和可交付量 |
| 名字、别名、合并层和授权根 | [原始分量与标签](NAMES.md)、[目录与线索查询](TREE.md)、[组合与绑定](../pkg/namespace/layers.go)，[Linux 与 OCI 适配](../pkg/namespace/adapters.go) | 驱动解出相应编码和父代次，合并层独立核实可见性，交付层单独检查权限 |

**调用顺序**　接入程序询问可用能力，选择驱动，创建只含授权边界的计划。确认后引擎只打开批准的来源，按需重组卷并切分分区，再执行 `Probe → Open → Next`。每批对象交给目录与证据模块。`MapObjectLimit` 将文件范围转为只读视图。写出前再次检查来源与依据，[可复用索引](INDEX.md)、交付和断点由引擎掌管。驱动不得另开路径或自定权限。

**分层的例外**　Btrfs 在驱动内部依次访问系统块组、chunk tree 和各文件树，不能要求它在探测前先交付单一线性卷。OverlayFS 则先由底层解析器产生目录与对象，经合并和绑定再提交对象。后续接入分布式系统时，应将已授权、版本固定的对象集合交给来源层，不能只凭一个网络共享目录推断历史数据。

## 兼容性矩阵

“样本”表示部分场景有端到端验证。“驱动可接”表示所列的基础读取可以用现有接口表达，仍要编写专有驱动。“补共用层”列出应优先补的可复用方法。“需输入”表示还缺专门来源或证据。后面三类都不能视为现有产品支持清单。

各行的反例是后续驱动进入验收前需要覆盖的最小问题。相同底层方法复用时，磁盘格式的校验条件仍由对应模块给出。

### 本地磁盘与移动存储

| 文件系统与依据 | 基础方法及专有解析 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [ext2、ext3、ext4](https://docs.kernel.org/filesystems/ext4/index.html) | 块组、位图、目录松弛区、[间接指针和 extent、内联](https://docs.kernel.org/filesystems/ext4/ifork.html)、[JBD2](https://docs.kernel.org/filesystems/ext4/journal.html) 版本 | inode 复用、未写入 extent、撤销事务、外置日志缺失 | 样本 · [ext4](verification/M2-ext4.md) 覆盖部分家族布局及[独立外置日志](verification/M3-extjournal.md)。完整回放、旧卷和其他变体待补 |
| [XFS](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/) | 大端字段、分配组、复合块号、短目录、数据叉、BMBT、反向归属及共享、独立日志或实时设备 | 共享中段无法认领时只输出两端。外部成员缺失不能退回数据设备同一偏移 | 样本 · [XFS v5](verification/M2-xfs.md)。[外部日志、部分目录页和传统实时区](verification/M3-xfs-devices.md) 已验证，分组实时区未接入 |
| [NTFS](https://learn.microsoft.com/en-us/windows/win32/devnotes/master-file-table) | MFT、扇区修正、序列号、[驻留与非驻留属性](https://learn.microsoft.com/en-us/windows/win32/devnotes/attribute-record-header)、runlist、名字、命名流、稀疏和压缩单元 | 父记录已复用、扩展记录断链、负增量、坏扇区、同名不同流 | 样本 · [单记录、命名流、LZNT1](verification/M2-ntfs.md)。需补按引用序列拼接扩展记录 |
| [FAT12 / FAT16 / FAT32、VFAT](https://academy.cba.mit.edu/classes/networking_communications/SD/FAT.pdf) | 变宽表项、簇链、短名与长名拼接、目录项删除和多个分配表 | 跨扇区 FAT12 表项、链成环、长名校验不符。链被清除后连续性只能推测 | 样本 · [双表、簇链和长短名字](verification/FS-fat.md)。仍需更广泛的代码页、已删目录和重建验证 |
| [exFAT](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification) | 目录项组、校验、簇位图、NoFatChain、有效长度和文件长度分离 | 连续文件无需 FAT 链，已分配但未初始化的尾部不能泄露旧字节 | 样本 · [主备区、连续及链式分配、位图、有效长度](verification/FS-fat.md)。事务回放与厂商扩展仍需独立验证 |
| [ReFS](https://learn.microsoft.com/en-us/windows-server/storage/refs/refs-overview) | 副本、完整性流、共享区间、存储空间层分离。具体磁盘版本需要额外证据 | 不由产品功能说明推断页布局。未知版本只报告线索 | 需输入 · 版本化磁盘样本和可验证的页规格。已有区间、共享和修复证据可承接结果 |
| [HFS+ / HFSX](https://developer.apple.com/library/archive/technotes/tn/tn1150.html) | 目录与溢出树、资源叉、属性、硬链接、名字比较策略 | 数据叉相同而资源叉不同，规范化后同名的对象均保留 | 补共用层 · 资源叉可复用 Stream。大端 UTF-16 组件可用 [names](NAMES.md)，仍需卷特有的规范化和比较规则，目录树与溢出树分别解析 |
| [UFS1 / UFS2、FFS](https://raw.githubusercontent.com/freebsd/freebsd-src/main/sys/ufs/ufs/dinode.h) | 块、片段、直接与多级间接、不同指针宽度与代次 | 尾片段不能扩大到整块，相同位置不同代次分别记账 | 驱动可接 · 复用受检块号、切片、代次和树遍历保护。设备字节序和间接块单独实现 |
| [JFS](https://raw.githubusercontent.com/torvalds/linux/master/fs/jfs/jfs_inode.h)、[ReiserFS](https://raw.githubusercontent.com/torvalds/linux/v6.6/fs/reiserfs/reiserfs.h)、[MINIX](https://raw.githubusercontent.com/torvalds/linux/master/fs/minix/inode.c) | 分别需要 inode 内树与范围、树项和小尾部、分区号及间接块。共享精确切片和有界遍历 | 树节点自引用、内嵌尾部与块范围重复、坏索引越界 | 驱动可接 · 按格式自有树或间接块读出碎片，分别验证树的分隔键方向和文件内嵌范围 |

### 写时复制、多设备与历史版本

| 文件系统与依据 | 必要的接口 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [Btrfs 磁盘格式](https://btrfs.readthedocs.io/en/latest/dev/On-disk-format.html) 和 [子卷](https://btrfs.readthedocs.io/en/latest/Subvolumes.html) | 先从系统块组引导，再按 chunk tree 映射逻辑地址到设备集合。树根、子卷、事务代次、共享和压缩 extent 独立建模 | 交换盘序、缺一个镜像、同 inode 跨子卷、快照共享部分区间、树块与代次不匹配 | 样本 · [RAID0/1、DUP、子卷、zlib](verification/BT-btrfs.md)和[副本冲突](REPLICAS.md)。仍需旧根筛选、其余编码和自有校验布局 |
| [OpenZFS](https://openzfs.github.io/openzfs-docs/Basic%20Concepts/index.html) | pool、[vdev 树](https://openzfs.github.io/openzfs-docs/man/master/7/zpoolconcepts.7.html)、一致事务根、数据集、对象、块指针、压缩及校验链 | 摘要相同的克隆保留各自身份。坏副本与可用副本分别记证据，不能假设是 Linux MD | 补共用层 · 可复用成员、版本、区间和证据。已有[元数据页](UNITS.md)和[选根](CHECKPOINTS.md)。仍需块指针、可嵌套副本和 RAID-Z |
| [APFS](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf) | 容器共享空间、检查点、物理和虚拟对象、对象映射与事务号、卷及快照 | 同对象号在两个事务指向不同位置。损坏最新检查点时旧视图须注明时间点 | 补共用层 · 快照键可表达版本。已有[固定时点查表](CHECKPOINTS.md)，仍需专有对象映射、完整检查点及名称规则。加密卷只接授权可读来源 |
| [NILFS2](https://docs.kernel.org/filesystems/nilfs2.html) | 以检查点和段为入口解析历史映射 | 被回收的旧段不能与最新映射混合 | 补共用层 · 可[固定历史时点](CHECKPOINTS.md)。驱动需实现段摘要、虚实地址转换和专有回放视图 |
| [VMFS](https://developer.broadcom.com/xapis/vmware-storage-policy-api/latest/vim.host.VmfsDatastoreOption.MultipleExtentInfo.html)、[VxFS](https://www.veritas.com/content/support/en_US/doc/79662239-159001995-0/v6486505-159001995) | 多 extent 数据存储、文件范围与版本识别。先取得可核实的磁盘格式资料和相应样本 | 虚拟磁盘文件和其内部来宾卷属于不同视图。禁止依次拼接未知成员 | 需输入 · 先补相应版本的格式与样本。VMFS 的虚拟盘作为嵌套输入，VxFS 独立解析 |

### 闪存、只读镜像与光盘

| 文件系统与依据 | 必要的接口 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [F2FS](https://docs.kernel.org/filesystems/f2fs.html) | 检查点、节点地址表、段有效性、日志演进和内联 | 回收后同一节点移位，不跨检查点套用当前表 | 样本 · [F2FS 实测](verification/FS-f2fs.md)包含[选择检查点](CHECKPOINTS.md)、版本位图、节点和段日志、常规文件、内联及空洞。多设备、加密和删除历史未实现 |
| [UBIFS / UBI](https://docs.kernel.org/filesystems/ubifs.html) | 物理擦除块到逻辑擦除块的独立来源层，再读索引、日志和压缩节点 | 多份逻辑擦除块版本冲突、坏块和缺卷 | 补共用层 · 需擦除块版本裁决与损伤标签。压缩节点须可作为下一级元数据视图 |
| [JFFS2](https://www.sourceware.org/jffs2/jffs2-html/)、[YAFFS2](https://yaffs.net/sites/yaffs.net/files/HowYaffsWorks.pdf) | 变长日志节点或 NAND 页、标签区、对象版本和覆盖关系 | 缺少页标签或校正状态时限制确定性，旧块不重复认领 | 补共用层 · 需按版本、范围和截断点合并。YAFFS 另需标签与主区的证据关联 |
| [EROFS](https://docs.kernel.org/filesystems/erofs.html) | 压缩物理簇、尾部合并、块内起点和外部数据源 | 同一簇内的不同逻辑范围，缺外部 blob 时禁止补零 | 补共用层 · 已有成员和正文切片。需补具体压缩格式与布局 |
| [SquashFS](https://docs.kernel.org/filesystems/squashfs.html) | 目录页、块长表、共享尾片、独立压缩与明文块 | 两个文件共享一个压缩单元，缺失只影响依赖该单元的文件范围 | 样本 · [元数据页](UNITS.md)和 [4.0](verification/SQ-squashfs.md) 的 gzip、明文、空洞、硬链接与跨页索引已联调。其他编码与已删除对象未支持 |
| [CramFS](https://www.kernel.org/doc/html/latest/filesystems/cramfs.html) | 每页末端指针、明文或压缩数据、零长度空洞及字节序 | 验证尾指针倒退、未对齐直接块和末页短读 | 驱动可接 · 基础切片、按页解码和字节读取已可用，需专门验证变体和真实样本 |
| [ISO 9660](https://ecma-international.org/publications-and-standards/standards/ecma-119/)、[UDF](https://ecma-international.org/publications-and-standards/standards/ecma-167/) | 描述符、逻辑扇区、名称扩展与分区映射、跨 extent 内容 | 光盘会话和视图分开，错误描述符、异名与不连续范围保留依据 | 驱动可接 · 会话用版本标识，文件用多段映射。UDF 的虚拟分区和备用表由专有视图解析 |
| [ZoneFS](https://docs.kernel.org/filesystems/zonefs.html) | 来源必须保留分区几何和可读边界，识别对设备状态的依赖 | 仅有线性转储时无法凭空确定写指针 | 需输入 · 需来源声明 zone 类型、长度、容量和写指针。仅凭普通镜像不宣布完整恢复 |

### 叠加、共享与非传统输入

| 体系与依据 | 应在何处接入 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) | [目录树合并](OVERLAY.md)。上层优先、whiteout、opaque、目录重定向、metacopy。名字、属性和数据提供者分别追踪 | 隐藏文件仍存在于下层。元数据在上而正文在下。缺层或重定向循环时不得越权追踪 | 样本 · [原生 ext4 层](OVERLAY.md)。其他下层驱动需提供带属性的目录，尚未按重定向追踪 |
| [OCI 镜像层](https://github.com/opencontainers/image-spec/blob/main/layer.md) | 先按清单顺序解释归档的增删，再应用目录合并。格式专用的 whiteout 标记在适配器归一 | 同一层新增项不能被该层针对下层的删除标记错误隐藏。禁止解包路径逃逸 | 样本 · [未压缩归档](OVERLAY.md)。压缩层另需有预算的可寻址归档视图 |
| [GFS2](https://docs.kernel.org/filesystems/gfs2/index.html)、[OCFS2](https://docs.kernel.org/filesystems/ocfs2.html) | 共享块设备与多节点日志的一致视图。保留每份日志和观测时点 | 缺节点日志时提供不确定性，离线分析不执行集群恢复写入 | 补共用层 · 需按节点和时点固定日志集合，缺少节点证据时降级 |
| [CephFS](https://docs.ceph.com/en/latest/cephfs/)、[HDFS](https://hadoop.apache.org/docs/current/hadoop-project-dist/hadoop-hdfs/HdfsDesign.html)、[Lustre](https://wiki.lustre.org/Introduction_to_Lustre) | 元数据快照与对象、块或条带提供者分离。按对象 ID、代次、布局和副本构造逻辑流 | 只有数据块时允许匿名内容，不能虚构目录。不同代次的块不得混装 | 需输入 · 需可重放的对象目录、版本和只读数据提供器。单盘目录接口不覆盖远端块服务 |
| [NFS](https://www.rfc-editor.org/rfc/rfc8881.html)、[SMB](https://learn.microsoft.com/en-us/windows-server/storage/file-server/file-server-smb-overview)、[9P](https://docs.kernel.org/filesystems/9p.html) | 当前共享、快照或服务端备份作为受限来源。删除恢复还需相应历史接口或后端镜像 | 客户端读取受限，不可报告已扫描服务端空闲块 | 需输入 · 需要客户端授权范围内的快照、服务端备份或离线后端。当前没有在线协议连接器 |
| [FUSE](https://docs.kernel.org/filesystems/fuse/fuse.html)、[tmpfs](https://docs.kernel.org/filesystems/tmpfs.html)、[procfs](https://docs.kernel.org/filesystems/proc.html) | 先确定具体后端或独立留存证据。框架协议、内存状态和动态视图区分处理 | 缺少持久来源时返回不可用，不按固定磁盘格式扫描 | 需输入 · 必须先知道后端格式或已留存的内存快照。动态内核视图没有通用删除记录 |

### 其他本地格式和专用输入

| 文件系统与依据 | 必要的接口 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [Classic HFS](https://docs.kernel.org/filesystems/hfs.html) | 旧式卷头、目录、数据叉与资源叉各自建流 | 本地编码和显示名冲突、仅资源叉有数据 | 补共用层 · 字节形式可用 [names](NAMES.md) 保留，仍需旧编码选择，不能套用 HFS+ 的统一名称规则 |
| [bcachefs](https://bcachefs.org/Snapshots/) | 按快照祖先查询同键记录，成员位置和副本分别留证 | 子快照删除记录阻止继续从祖先补入同名文件 | 补共用层 · 复用复合键与版本，需继承、遮蔽及按代次查找 |
| [HAMMER2](https://www.dragonflybsd.org/hammer/) | 卷和伪文件系统根、块引用、可变尾块与快照 | 尾块和正文长度不等，克隆同源但版本不同 | 驱动可接 · 复用版本、受检范围和共享映射。专有块引用必须校验 |
| [virtio-fs](https://docs.kernel.org/filesystems/virtiofs.html) | 来宾端只持有授权的共享路径 | 来宾不能从共享目录枚举宿主未分配空间 | 需输入 · 服务端历史或后端只读副本。协议本身不提供完整盘面 |
| [DAX](https://docs.kernel.org/filesystems/dax.html) | 先确定持久内存已取得一致副本，再按其文件系统解析 | 复制期间发生并发写入 | 需输入 · 访问方式与磁盘格式分开，需来源的持久性和一致性条件 |

## 与块设备层的边界

- [GPT 与 MBR](https://uefi.org/specs/UEFI/2.10/05_GUID_Partition_Table_Format.html)、[Linux MD](https://docs.kernel.org/admin-guide/md.html)、LVM2 [传统快照](https://docs.kernel.org/admin-guide/device-mapper/snapshot.html) 和 [精简池](https://docs.kernel.org/admin-guide/device-mapper/thin-provisioning.html) 在文件系统之前生成只读卷视图。[Btrfs 接入实验](verification/BT-btrfs.md)和 ZFS 自身的跨设备布局由专用模块解释，可复用范围和冗余读取。
- [QCOW2](https://www.qemu.org/docs/master/interop/qcow2.html) 等虚拟磁盘由独立视图处理父链、零区间和版本。父文件必须在来源白名单内。镜像内部的路径不能触发任意文件或网络访问。
- [VHDX](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-vhdx/4f4449cf-af59-45da-9045-c4950b9438b2)、[VMDK 和 VDI](https://www.qemu.org/docs/master/system/images.html) 需分别识别格式、范围和父层。镜像里的父文件定位信息仅是待核对线索。父层缺失不能把未覆盖区间当作零。
- [Android 动态分区](https://source.android.com/docs/core/ota/dynamic_partitions/implement)可使用分段映射，先核实 super 元数据和槽位。[dm-verity](https://docs.kernel.org/6.2/admin-guide/device-mapper/verity.html) 的块校验要单独保留可信依据。[Windows Storage Spaces](https://learn.microsoft.com/en-us/windows-server/storage/storage-spaces/overview) 需要独立的池与虚拟磁盘布局，不能套用 Linux MD 的成员规则。以上均为设计项。
- 对 [fscrypt](https://docs.kernel.org/filesystems/fscrypt.html) 等保护层，仅消费经过授权且可用的解密视图。目录名和正文的可读性单独记录。
- 无论嵌套多少层，读请求只能缩小已授权范围。[列候选和选取版本](SELECTION.md) 不会让跨卷复用的短编号获得唯一身份。启用一种驱动不扩大成员集合、目录授权或交付目的地。所有层共享取消、资源上限、缺口和冲突语义。

## 设计验收的四个问题

1. 若将同一份正文映射到两块盘、两个快照和两个硬链接，能否同时证明只读了哪些字节、恢复了几个对象、各自有哪些名字？
2. 若覆盖中间一段、丢一块成员或缺一个压缩单元，能否精确说明逻辑损失和可交付部分？
3. 若路径在当前层隐藏、旧快照可见且底层仍分配，能否分别回答用户要恢复哪个版本、按什么权限交付？
4. 若换源、换代次、更改驱动版本或中途退出，能否拒绝不相容断点，并用独立原件逐字节复核？

上述能力分阶段验收。没有足够证据的场景保持未测或不支持，不用成功识别卷头抵扣文件恢复验收。
