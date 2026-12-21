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
| 来源集合 | 为每个成员绑定身份、角色、版本、授权范围与已知缺口。成员顺序不能替代身份 | 卷号、成员号、外部日志、实时区、元数据设备的核对规则 |
| 只读视图 | 范围切片、重定位、非对齐读、精确元数据读取、流式读取、缺段传递。长读可取消 | 定位超级块，按磁盘格式解码。缺失字节不得当作零值字段 |
| 地址计算 | 字节序、受检加乘、块到字节、界限、环检测、遍历深度和访问上限，[下界分隔树点查与缺页隔离](../pkg/btree/tree.go) | FAT 链、间接指针、extent、B 树、跳表与分配组的键和值 |
| 内容映射 | 逻辑区间连续、有序且无重叠。支持碎片、元数据内嵌、明确定义的零、缺失、读错、共享、镜像和重建依据 | 文件实际长度、初始化长度、块所有权、空洞和复用判断 |
| [变换单元](UNITS.md) | 对压缩、纠删或经授权可读的加密层记录输入依赖、算法和输出范围。缺输入则标受影响的整个解码单元。限制内存、解码字节和递归层数 | 编码参数、校验域、字典及块边界。缺少可用密钥时报告不可读，不猜测凭据 |
| 一致性及版本 | 来源版本、卷、树根、快照、对象号、代次、流分别记账。回放只构造新视图。[传统快照](verification/M4-lvm.md) 已验证同号文件跨版本分离 | 提交、撤销、校验、写时复制根选择和事务顺序 |
| 路径与命名空间 | 原始名字与显示名分开，多个父引用、硬链接、别名、层级遮蔽和可见性单列。内容、元数据、名字各自有来源 | 编码、大小写、规范化、父代次、目录删除标志、重定向及可见性规则 |
| 分配与复用 | [按视图查询当前占用和历次认领](verification/M3-usage.md)，区分共享、重新分配与已确认写入。当前空闲不能证明从未复用 | 位图、空间树、分配日志、时间线和对象身份 |
| 恢复决策 | 将内容完整性、名称确信度、版本、当前分配和交付范围分开。限制目录时要求有可信祖先链 | 证据、冲突、失败原因。驱动不可自行批准、命名宿主路径或导出 |
| 调度与续跑 | 按来源限流，按驱动存识别结果、遍历游标和未处理范围，绑定版本，统一去重、重放和回执 | 有界探测、可重放批次、稳定对象标识与可诊断的不支持特性 |

**实现边界。** 当前只读视图、缺口、已知零、区间映射、范围、预算、格式驱动、断点和交付已有普通文件验证。[多来源授权和范围追溯](STORAGE.md) 已覆盖切片、顺序拼接、给定条带及驱动独立读取成员。[分段地址表](../examples/sections/sections_test.go) 可描述非零逻辑起点、共享引用、稀疏区间、成员不足及各段条带宽度变化。[Linux MD](MD.md) 在支持的布局下提供镜像核对和校验重建。[精简卷实验](verification/M4-lvm.md)已区分当前读值、历史内容、已释放和映射未知。完整事务回放、编码转换、分布式一致性和容器语义需分别落地。接口若不能表达数据来源，就保留证据并暂停交付。不得伪造连续物理地址绕过限制。

## 兼容性矩阵

各行的反例是后续驱动进入验收前需要覆盖的最小问题。相同底层方法复用时，磁盘格式的校验条件仍由对应模块给出。

### 本地磁盘与移动存储

| 文件系统与依据 | 基础方法及专有解析 | 必测反例 |
| --- | --- | --- |
| [ext2、ext3、ext4](https://docs.kernel.org/filesystems/ext4/index.html) | 块组、位图、目录松弛区、[间接指针和 extent、内联](https://docs.kernel.org/filesystems/ext4/ifork.html)、[JBD2](https://docs.kernel.org/filesystems/ext4/journal.html) 版本 | inode 复用、未写入 extent、撤销事务、外置日志缺失 |
| [XFS](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/) | 大端字段、分配组、复合块号、短目录、数据叉、BMBT、反向归属及共享、独立日志或实时设备 | 共享中段无法认领时只输出两端。外部成员缺失不能退回数据设备同一偏移 |
| [NTFS](https://learn.microsoft.com/en-us/windows/win32/devnotes/master-file-table) | MFT、扇区修正、序列号、[驻留与非驻留属性](https://learn.microsoft.com/en-us/windows/win32/devnotes/attribute-record-header)、runlist、名字、命名流、稀疏和压缩单元 | 父记录已复用、扩展记录断链、负增量、坏扇区、同名不同流 |
| [FAT12 / FAT16 / FAT32、VFAT](https://academy.cba.mit.edu/classes/networking_communications/SD/FAT.pdf) | 变宽表项、簇链、短名与长名拼接、目录项删除和多个分配表 | 跨扇区 FAT12 表项、链成环、长名校验不符。链被清除后连续性只能推测 |
| [exFAT](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification) | 目录项组、校验、簇位图、NoFatChain、有效长度和文件长度分离 | 连续文件无需 FAT 链，已分配但未初始化的尾部不能泄露旧字节 |
| [ReFS](https://learn.microsoft.com/en-us/windows-server/storage/refs/refs-overview) | 副本、完整性流、共享区间、存储空间层分离。具体磁盘版本需要额外证据 | 不由产品功能说明推断页布局。未知版本只报告线索 |
| [HFS+ / HFSX](https://developer.apple.com/library/archive/technotes/tn/tn1150.html) | 目录与溢出树、资源叉、属性、硬链接、名字比较策略 | 数据叉相同而资源叉不同，规范化后同名的对象均保留 |
| [UFS1 / UFS2、FFS](https://raw.githubusercontent.com/freebsd/freebsd-src/main/sys/ufs/ufs/dinode.h) | 块、片段、直接与多级间接、不同指针宽度与代次 | 尾片段不能扩大到整块，相同位置不同代次分别记账 |
| [JFS](https://raw.githubusercontent.com/torvalds/linux/master/fs/jfs/jfs_inode.h)、[ReiserFS](https://raw.githubusercontent.com/torvalds/linux/v6.6/fs/reiserfs/reiserfs.h)、[MINIX](https://raw.githubusercontent.com/torvalds/linux/master/fs/minix/inode.c) | 分别需要 inode 内树与范围、树项和小尾部、分区号及间接块。共享精确切片和有界遍历 | 树节点自引用、内嵌尾部与块范围重复、坏索引越界 |

### 写时复制、多设备与历史版本

| 文件系统与依据 | 必要的接口 | 必测反例 |
| --- | --- | --- |
| [Btrfs 磁盘格式](https://btrfs.readthedocs.io/en/latest/dev/On-disk-format.html) 和 [子卷](https://btrfs.readthedocs.io/en/latest/Subvolumes.html) | 先从系统块组引导，再按 chunk tree 映射逻辑地址到设备集合。树根、子卷、事务代次、共享和压缩 extent 独立建模 | 交换盘序、缺一个镜像、同 inode 跨子卷、快照共享部分区间、树块与代次不匹配 |
| [OpenZFS](https://openzfs.github.io/openzfs-docs/Basic%20Concepts/index.html) | pool、[vdev 树](https://openzfs.github.io/openzfs-docs/man/master/7/zpoolconcepts.7.html)、一致事务根、数据集、对象、块指针、压缩及校验链 | 摘要相同的克隆保留各自身份。坏副本与可用副本分别记证据，不能假设是 Linux MD |
| [APFS](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf) | 容器共享空间、检查点、物理和虚拟对象、对象映射与事务号、卷及快照 | 同对象号在两个事务指向不同位置。损坏最新检查点时旧视图须注明时间点 |
| [NILFS2](https://docs.kernel.org/filesystems/nilfs2.html) | 以检查点和段为入口解析历史映射 | 被回收的旧段不能与最新映射混合 |
| [VMFS](https://developer.broadcom.com/xapis/vmware-storage-policy-api/latest/vim.host.VmfsDatastoreOption.MultipleExtentInfo.html)、[VxFS](https://www.veritas.com/content/support/en_US/doc/79662239-159001995-0/v6486505-159001995) | 多 extent 数据存储、文件范围与版本识别。先取得可核实的磁盘格式资料和相应样本 | 虚拟磁盘文件和其内部来宾卷属于不同视图。禁止依次拼接未知成员 |

### 闪存、只读镜像与光盘

| 文件系统与依据 | 必要的接口 | 必测反例 |
| --- | --- | --- |
| [F2FS](https://docs.kernel.org/filesystems/f2fs.html) | 检查点、节点地址表、段有效性、日志演进和内联 | 回收后同一节点移位，不跨检查点套用当前表 |
| [UBIFS / UBI](https://docs.kernel.org/filesystems/ubifs.html) | 物理擦除块到逻辑擦除块的独立来源层，再读索引、日志和压缩节点 | 多份逻辑擦除块版本冲突、坏块和缺卷 |
| [JFFS2](https://www.sourceware.org/jffs2/jffs2-html/)、[YAFFS2](https://yaffs.net/sites/yaffs.net/files/HowYaffsWorks.pdf) | 变长日志节点或 NAND 页、标签区、对象版本和覆盖关系 | 缺少页标签或校正状态时限制确定性，旧块不重复认领 |
| [EROFS](https://docs.kernel.org/filesystems/erofs.html)、[SquashFS](https://docs.kernel.org/filesystems/squashfs.html)、[CramFS](https://www.kernel.org/doc/html/latest/filesystems/cramfs.html) | 压缩簇、元数据块、共享尾片段、外部数据源，解码单元和文件范围分离 | 两个文件共享一个压缩单元。缺少压缩输入只影响依赖该单元的范围 |
| [ISO 9660](https://ecma-international.org/publications-and-standards/standards/ecma-119/)、[UDF](https://ecma-international.org/publications-and-standards/standards/ecma-167/) | 描述符、逻辑扇区、名称扩展与分区映射、跨 extent 内容 | 光盘会话和视图分开，错误描述符、异名与不连续范围保留依据 |
| [ZoneFS](https://docs.kernel.org/filesystems/zonefs.html) | 来源必须保留分区几何和可读边界，识别对设备状态的依赖 | 仅有线性转储时无法凭空确定写指针 |

### 叠加、共享与非传统输入

| 体系与依据 | 应在何处接入 | 必测反例 |
| --- | --- | --- |
| [OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) | [目录树合并](OVERLAY.md)。上层优先、whiteout、opaque、目录重定向、metacopy。名字、属性和数据提供者分别追踪 | 隐藏文件仍存在于下层。元数据在上而正文在下。缺层或重定向循环时不得越权追踪 |
| [OCI 镜像层](https://github.com/opencontainers/image-spec/blob/main/layer.md) | 先按清单顺序解释归档的增删，再应用目录合并。格式专用的 whiteout 标记在适配器归一 | 同一层新增项不能被该层针对下层的删除标记错误隐藏。禁止解包路径逃逸 |
| [GFS2](https://docs.kernel.org/filesystems/gfs2/index.html)、[OCFS2](https://docs.kernel.org/filesystems/ocfs2.html) | 共享块设备与多节点日志的一致视图。保留每份日志和观测时点 | 缺节点日志时提供不确定性，离线分析不执行集群恢复写入 |
| [CephFS](https://docs.ceph.com/en/latest/cephfs/)、[HDFS](https://hadoop.apache.org/docs/current/hadoop-project-dist/hadoop-hdfs/HdfsDesign.html)、[Lustre](https://wiki.lustre.org/Introduction_to_Lustre) | 元数据快照与对象、块或条带提供者分离。按对象 ID、代次、布局和副本构造逻辑流 | 只有数据块时允许匿名内容，不能虚构目录。不同代次的块不得混装 |
| [NFS](https://www.rfc-editor.org/rfc/rfc8881.html)、[SMB](https://learn.microsoft.com/en-us/windows-server/storage/file-server/file-server-smb-overview)、[9P](https://docs.kernel.org/filesystems/9p.html) | 当前共享、快照或服务端备份作为受限来源。删除恢复还需相应历史接口或后端镜像 | 客户端读取受限，不可报告已扫描服务端空闲块 |
| [FUSE](https://docs.kernel.org/filesystems/fuse/fuse.html)、[tmpfs](https://docs.kernel.org/filesystems/tmpfs.html)、[procfs](https://docs.kernel.org/filesystems/proc.html) | 先确定具体后端或独立留存证据。框架协议、内存状态和动态视图区分处理 | 缺少持久来源时返回不可用，不按固定磁盘格式扫描 |

## 与块设备层的边界

- [GPT 与 MBR](https://uefi.org/specs/UEFI/2.10/05_GUID_Partition_Table_Format.html)、[Linux MD](https://docs.kernel.org/admin-guide/md.html)、LVM2 [传统快照](https://docs.kernel.org/admin-guide/device-mapper/snapshot.html) 和 [精简池](https://docs.kernel.org/admin-guide/device-mapper/thin-provisioning.html) 在文件系统之前生成只读卷视图。[Btrfs 接入实验](verification/BT-btrfs.md)和 ZFS 自身的跨设备布局由专用模块解释，可复用范围和冗余读取。
- [QCOW2](https://www.qemu.org/docs/master/interop/qcow2.html) 等虚拟磁盘由独立视图处理父链、零区间和版本。父文件必须在来源白名单内。镜像内部的路径不能触发任意文件或网络访问。
- 对 [fscrypt](https://docs.kernel.org/filesystems/fscrypt.html) 等保护层，仅消费经过授权且可用的解密视图。目录名和正文的可读性单独记录。
- 无论嵌套多少层，读请求只能缩小已授权范围。启用一种驱动不扩大成员集合、目录授权或交付目的地。所有层共享取消、资源上限、缺口和冲突语义。

## 设计验收的四个问题

1. 若将同一份正文映射到两块盘、两个快照和两个硬链接，能否同时证明只读了哪些字节、恢复了几个对象、各自有哪些名字？
2. 若覆盖中间一段、丢一块成员或缺一个压缩单元，能否精确说明逻辑损失和可交付部分？
3. 若路径在当前层隐藏、旧快照可见且底层仍分配，能否分别回答用户要恢复哪个版本、按什么权限交付？
4. 若换源、换代次、更改驱动版本或中途退出，能否拒绝不相容断点，并用独立原件逐字节复核？

上述能力分阶段验收。没有足够证据的场景保持未测或不支持，不用成功识别卷头抵扣文件恢复验收。
