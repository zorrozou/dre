# 从常见文件系统倒推恢复接口

首版仍按 [路线图](ROADMAP.md) 交付 ext4、XFS、NTFS、雕刻和约定的卷重组。本表用于检验接口能否容纳后续驱动。列入表内只代表做过设计评审。实现、样本、限制和平台验证以 [进度与证据](../STATUS.md) 为准。对于没有足够公开磁盘规格的产品，只列可观察能力与输入需求。

## 接入判断

1. 已有逻辑卷，能用现有内容区间、名字和版本描述文件时，新增文件系统驱动、注册项与测试即可。
2. 需要额外成员、历史根、外部日志或特别编码时，先检查来源、视图与内容变换接口。缺少的通用能力只实现一次，私有盘面结构留在驱动。
3. 多个目录叠加成一个命名空间时，上层以目录树和对象引用为输入。下层文件系统仍负责定位字节。
4. 只有远程共享、API 或内存对象时，先确认可用证据。能枚举当前文件不代表能读取删除空间。
5. 格式雕刻只消费字节视图。即使识别并校验出正文，也不能据此恢复目录、用户或快照归属。

旧布局方法可使用 [PriorExpansion](../pkg/fsdriver/prior.go) 声明发现阶段需要的解压上限。索引复用须核对该上限，参见 [GZIP 分片](verification/ET07-gzip.md)。

## 框架需要提供的基础方法

| 责任 | 公共能力与约束 | 驱动提供 |
| --- | --- | --- |
| 来源集合 | 为每个成员绑定身份、角色、版本、授权范围与已知缺口。可选[物理采集校验](verification/MP01-capture.md)及[逻辑成员摘要](MEMBER_CHECKS.md)。成员顺序不能替代身份 | 卷号、成员号、外部日志、实时区、元数据设备的核对规则 |
| 只读视图 | 范围切片、重定位、非对齐读、精确元数据读取、流式读取、缺段传递。长读可取消 | 定位超级块，按磁盘格式解码。缺失字节不得当作零值字段 |
| 地址计算 | 字节序、受检加乘、块到字节、界限、环检测、遍历深度和访问上限，[下界分隔树点查与缺页隔离](../pkg/btree/tree.go) | FAT 链、间接指针、extent、B 树、跳表与分配组的键和值 |
| 内容映射 | 逻辑区间连续、有序且无重叠。支持碎片、元数据内嵌、明确定义的零、缺失、读错、共享、镜像和重建依据 | 文件实际长度、初始化长度、块所有权、空洞和复用判断 |
| [变换单元](UNITS.md) | 对压缩、纠删或经授权可读的加密层记录输入依赖、算法和输出范围。缺输入则标受影响的整个解码单元。限制内存、解码字节和递归层数 | 编码参数、校验域、字典及块边界。缺少可用密钥时报告不可读，不猜测凭据 |
| 一致性及版本 | 来源版本、卷、树根、快照、对象号、代次、流分别记账。回放只构造新视图。[传统快照](verification/M4-lvm.md) 已验证同号文件跨版本分离 | 提交、撤销、校验、写时复制根选择和事务顺序 |
| 路径与命名空间 | 原始名字与显示名分开，多个父引用、硬链接、别名、层级遮蔽和可见性单列。内容、元数据、名字各自有来源 | 编码、大小写、规范化、父代次、目录删除标志、重定向及可见性规则 |
| 分配与复用 | [按视图查询当前占用和历次认领](verification/M3-usage.md)，区分共享、重新分配与已确认写入。可将[新卷证据投影到旧文件](ALLOCATION.md)。当前空闲不能证明从未复用 | 位图、空间树、分配日志、时间线和对象身份 |
| 恢复决策 | 将内容完整性、名称确信度、版本、当前分配和交付范围分开。限制目录时要求有可信祖先链 | 证据、冲突、失败原因。驱动不可自行批准、命名宿主路径或导出 |
| 调度与续跑 | [按来源限流](verification/RU02-source-rate.md)，按驱动存识别结果、遍历游标和未处理范围，绑定版本，统一去重、重放和回执 | 有界探测、可重放批次、稳定对象标识与可诊断的不支持特性 |

**实现边界。** 当前只读视图、缺口、已知零、区间映射、范围、预算、格式驱动、断点和交付已有普通文件验证。[多来源授权和范围追溯](STORAGE.md) 已覆盖切片、顺序拼接、给定条带及驱动独立读取成员。共用物理卷的基础 LV 先验证[卷组版本和不重叠范围](verification/M4-graph.md)，驱动只接收授权的逻辑成员。[分段地址表](../examples/sections/sections_test.go) 可描述非零逻辑起点、共享引用、稀疏区间、成员不足及各段条带宽度变化。[Linux MD](MD.md) 在支持的布局下提供镜像核对和校验重建。[精简卷实验](verification/M4-lvm.md)已区分当前读值、历史内容、已释放和映射未知。完整事务回放、编码转换、分布式一致性和容器语义需分别落地。接口若不能表达数据来源，就保留证据并暂停交付。不得伪造连续物理地址绕过限制。

## 先确认本次构建能做什么

`dre capabilities --details` 只读进程内注册表，不打开镜像。Go 调用方可用 `dre.Describe()` 或 `eng.Describe()`，后者包含该实例注册的第三方驱动。默认 `dre capabilities` 保留原有简表。每行列出驱动声明的可选动作，对应公开样本的边界。可交付性还要由镜像探测、分配依据、版本和本次授权决定。

| 驱动 | 版本 | 类别 | 声明与接口 | 已验边界 |
| --- | --- | --- | --- | --- |
| `lucene` | `lucene/3` | carver | — | [123 项分类、后缀提示和索引复核](verification/M3-lucene.md)与[多尾校验](CRC.md)，不证明原路径 |
| `7z` | `7z/1` | carver | — | [起始头与后继头双 CRC](verification/M3-containers.md) |
| `rar` | `rar/1` | carver | — | [RAR 4 和 RAR 5 单卷、成员与结束记录](verification/M3-containers.md) |
| `ar` | `ar/1` | carver | — | [成员边界、长名表和嵌套](verification/M3-records.md) |
| `cpio` | `cpio/1` | carver | — | [两种端序二进制、odc、newc、crc](verification/M3-records.md) |
| `tar` | `tar/1` | carver | — | [多成员、局部扩展和已知前段](verification/M3-records.md) |
| `lzop` | `lzop/1` | carver | — | [LZO1X 数据块、差分与可选校验](verification/M3-packed.md) |
| `lz4` | `lz4/1` | carver | — | [块校验和整帧校验](verification/M3-packed.md) |
| `xz` | `xz/1` | carver | — | [LZMA2、差分、校验和索引](verification/M3-xz.md) |
| `lzma` | `lzma/1` | carver | — | [LZMA 原始长度和结束标志](verification/M3-xz.md) |
| `zstd` | `zstd/1` | carver | — | [单帧、窗口和可选校验](verification/M3-packed.md) |
| `zlib` | `zlib/1` | carver | — | [四类 32 KiB 窗口无字典流](verification/M3-packed.md) |
| `bzip2` | `bzip2/1` | carver | — | [单流多块与非字节对齐结尾](verification/M3-packed.md) |
| `gzip` | `recovery/5` | carver | — | [流和预算](verification/M2-carving.md)，不等于文件系统压缩 |
| `mkv` | `mkv/1` | carver | — | [Matroska 与 WebM 的分段、轨道和媒体块](verification/M3-mkv.md) |
| `mp4` | `mp4/1` | carver | — | [MP4、MOV、M4A、3GP 与分段媒体](verification/M3-mp4.md) |
| `rpm` | `rpm/1` | carver | — | [RPM v4、v6 包边界与正文摘要](verification/FC07-rpm.md) |
| `pgheap` | `pgheap/1` | carver | — | [PostgreSQL 堆页与页校验](verification/FC07-pgheap.md) |
| `pgwal` | `pgwal/1` | carver | — | [PostgreSQL 日志段与跨页记录](verification/FC07-pgwal.md) |
| `innodb` | `innodb/1` | carver | — | [InnoDB 独立表空间](verification/FC07-innodb.md) |
| `translog` | `translog/1` | carver | — | [Elasticsearch v3 日志头与连续操作片段](verification/FC06-translog.md) |
| `translog-hint` | `translog-hint/1` | carver | — | [旧分块线索，不能证明日志类型](verification/FC06-hint.md) |
| `binlog` | `binlog/1` | carver | — | [MySQL 二进制日志与事件校验](verification/M3-binlog.md) |
| `mp3` | `mp3/1` | carver | — | [MP3 音频帧、ID3 与校验](verification/M3-mp3.md) |
| `flv` | `flv/1` | carver | — | [FLV 标签、元数据长度和前缀](verification/M3-flv.md) |
| `ogg` | `ogg/1` | carver | — | [Ogg 页校验、交错流与完整页前缀](verification/M3-ogg.md) |
| `tiff` | `tiff/1` | carver | — | [TIFF 与 BigTIFF 的目录、条带与图块](verification/M3-tiff.md) |
| `bmp` | `bmp/1` | carver | — | [非压缩 DIB 的行宽和长度](verification/M3-lengths.md) |
| `webp` | `webp/1` | carver | — | [RIFF 与静态 VP8、VP8L](verification/M3-lengths.md) |
| `wav` | `wav/1` | carver | — | [RIFF 与 PCM 帧](verification/M3-lengths.md) |
| `sqlite` | `sqlite/1` | carver | — | [主库页数与第一页](verification/M3-lengths.md) |
| `iso` | `iso/1` | carver | — | [按主卷描述符确定镜像边界](verification/M3-lengths.md) |
| `jpeg` | `jpeg/2` | carver | — | [多扫描、重启标记和内嵌图片](verification/M3-images.md)、[连续 MPF 多图](verification/FC03-multi-picture.md) |
| `png` | `png/1` | carver | — | [逐块 CRC 和连续 IDAT](verification/M3-images.md) |
| `gif` | `gif/1` | carver | — | [多帧与扩展数据块](verification/M3-images.md) |
| `zip` | `zip/2` | carver | — | [单卷 ZIP、ZIP64、成员大小和 CRC](verification/M3-zip.md)，另可核对 [XLSX 关系及单元格结构](verification/FC03-xlsx.md) |
| `zip-entry` | `zip-entry/2` | carver | — | [无中央目录的独立本地记录](verification/FC03-zip-entry.md)、[后写大小的 DEFLATE](verification/FC03-zip-stream.md) |
| `cfb` | `cfb/2` | carver | — | [复合文档扇区、目录及流](verification/FC03-cfb.md)，另可核对部分 [BIFF8 工作簿](verification/FC03-biff.md)的记录结构 |
| `emf` | `emf/1` | carver | — | [EMF 记录链和尾部约束](verification/FC03-emf.md) |
| `pdf` | `pdf/1` | carver | — | [交叉引用、线性化和增量版本](verification/M3-pdf.md) |
| `elf` | `elf/1` | carver | — | [ELF 32 和 64 位](verification/M3-elf.md) |
| `pe` | `pe/1` | carver | — | [PE32 和 PE32+](verification/M3-pe.md) |
| `class` | `class/1` | carver | — | [Java 类常量池、成员与属性边界](verification/M3-class.md) |
| `macho` | `macho/1` | carver | — | [Mach-O 和多架构容器](verification/M3-macho.md) |
| `text` | `text/1` | carver | — | [按块识别并保留原始文本片段](verification/FC06-blocks.md) |
| `btrfs` | `12` | filesystem | live locate lzo1x multi_device retained_snapshots zlib zstd | [已提交树、子卷、可达快照与混合块组的已知树页](verification/BT-btrfs.md)，未检索释放的旧根 |
| `cramfs` | `1` | filesystem | live zlib | [FSID v2、两种字节序、空洞与数据共享](verification/CR-cramfs.md) |
| `erofs` | `4` | filesystem | live multi_device deflate lz4 zstd | [常规文件、内联尾部、分块、LZ4、Zstandard、DEFLATE 与外部数据源](verification/ER-erofs.md) |
| `exfat` | `3` | filesystem | allocation allocation_history live deleted | [exFAT 引导区、连续和链式分配](verification/FS-fat.md)。不回放事务 |
| `ext4` | `41` | filesystem | inode_map inode_details inode_inspection directory_inspection directory_history directory_file_history live_directories multi_device allocation allocation_history live deleted locate aggressive backup backup-gdt fast-commit journal normal orphan prior-journal prior-orphan prior-orphan-home prior-orphan-log prior-unmount raw-gzip-leaves raw-gzip-tree raw-leaves raw-tree raw-zip-leaves raw-zip-tree replay replay-empty replay-journal replay-orphan replay-points block_probe backup_probe | [传统块指针](verification/ET08-pointers.md)、[目录的日志证据](verification/ET08-history.md)、[系统区与文件映射](verification/ET09-system.md)、[inode、目录、小样本内部日志](verification/M2-ext4.md)、[组描述符 CRC16](verification/ET-gdt.md)、[孤儿名单](verification/M3-orphan.md)、[删除后写入普通数据块](verification/ET03-open-data.md)、[多段更新与撤销记录](verification/ET03-open-fragments.md)和[历史索引页](verification/M3-history.md)、[孤立叶](verification/M3-fragments.md)和[外部日志及小目录历史名](verification/M3-extjournal.md)、[旧布局的外部树](PRIOR_TREE.md)及[无父叶组合](CHAINS.md)、[显式零假设](HYPOTHESES.md)及[块长探测](BLOCK_PROBE.md)、[备份超级块和组描述符表](verification/M3-ext-backup.md)、[多布局盘点](BACKUPS.md)、[旧日志内联恢复](verification/M3-prior-journal.md)及[按原件摘要核对 extent](verification/M3-extent-digest.md)、[重格式化前的孤儿名单](verification/M3-prior-orphan.md)、[旧名单事务](verification/M3-orphan-log.md)、[未提交末尾核对](verification/M3-orphan-home.md)、[内部日志只读恢复](verification/M3-active.md)、[快速提交](verification/M3-fast-commit.md)、[删除名字后的稀疏写入](verification/ET03-open-sparse.md)、[首尾空洞](verification/ET03-open-boundaries.md)、[未写预留](verification/ET03-open-unwritten.md) |
| `f2fs` | `1` | filesystem | live | [4 KiB 单成员、干净检查点](verification/FS-f2fs.md)，尚无删除和非正常关机回放 |
| `fat` | `2` | filesystem | allocation allocation_history live deleted | [FAT12/16/32 与 VFAT](verification/FS-fat.md)，已清除后继只记推测。独立历史查询限干净、双表一致的 FAT32 |
| `hfsplus` | `1` | filesystem | allocation live | [HFS+ 与 HFSX 目录、双叉及溢出树](verification/HF-hfsplus.md)，仅正常卸载的无日志样本 |
| `iso9660` | `1` | filesystem | locate live primary joliet rock-ridge | [单卷、三种目录与多段文件](verification/FS-iso9660.md) |
| `jffs2` | `2` | filesystem | live deleted lzo1x rtime zlib | [大小端主数据区、分段覆盖与末次删除](verification/FS-jffs2.md)，不接原始 NAND 带外区 |
| `ntfs` | `19` | filesystem | allocation allocation_history live deleted locate backup-boot bitmap-mirror directory-index root-index standard lznt1 | [单记录](verification/M2-ntfs.md)、[多记录数据流和属性列表](verification/M3-ntlist.md)、[系统区间与备用引导](verification/M3-ntboot.md)、[分段主文件表](verification/NT05-linked.md)、[外置列表](verification/NT05-external.md)、[记录位图扩展](verification/NT05-record-bitmap.md)、[共用扩展槽](verification/NT05-packed-records.md)、[卷分配位图分段](verification/NT05-volume-bitmap.md)、[卷位图镜像](verification/NT05-bitmap-mirror.md)、[双槽与缺盘快照](verification/NT05-split-pairs.md)、[小目录名称线索](verification/NT03-resident-index.md)、[大目录外置页](verification/NT03-directory-pages.md)、[删除后的混合流](verification/NT04-deleted-mixed.md) |
| `overlay` | `5` | filesystem | live multi_device merged_namespace | [授权目录层](OVERLAY.md)，不单独恢复下层被删除的文件 |
| `romfs` | `1` | filesystem | live locate | [Linux ROMFS 卷定位、目录链和硬链接](verification/RO-romfs.md) |
| `squashfs` | `5` | filesystem | live lz4 lzo1x xz zlib zstd | [4.0 的目录、块表与共享尾片](verification/SQ-squashfs.md)，支持 gzip、LZ4、LZO、[XZ](verification/SQ-xz.md)、Zstandard 和明文块 |
| `udf` | `1` | filesystem | live | [单物理分区、主备描述符、短长分配表、内联和稀疏内容](verification/UD-udf.md) |
| `xfs` | `72` | filesystem | allocation allocation_history live deleted locate multi_device backup before-truncate current journal link-target no-log physical-inodes physical-search released residue residue-trim standard surviving-groups truncated user-xattr v4 v4-free v4-owners v4-primary v4-released-names live_directory_methods v4-secondary v4-truncated backup_probe | [当前引用计数](verification/XF03-refcount.md)、[反向映射](verification/XF03-reverse.md)、[导出归属](verification/XF03-owners.md)、[共享次数](verification/XF03-sharing.md)、[内联属性](verification/XF03-attributes.md)、[单叶与跨块值](verification/XF03-attrleaf.md)、[多叶属性索引](verification/XF03-attrtree.md)、[属性区段树](verification/XF03-attrbmap.md)、[属性分批与重开](verification/XF03-attrreads.md)、[符号链接目标](verification/XF03-links.md)、[物理旧槽](verification/XF04-physical.md)、[分步分配](verification/XF06-staged.md)、[分次预留](verification/XF06-reservations.md)、[无日志旧槽搜索](verification/XF04-search.md)、[文件截短](verification/XF05-truncate.md)、[历史别名](verification/XF07-aliases.md)、[单块目录的旧名](verification/XF07-block-aliases.md)、[两页目录的旧名及映射核对](verification/XF07-leaf-history.md)、[多叶目录的同提交名称](verification/XF07-node-history.md)和[后续改名](verification/XF07-node-updates.md)、[改名后分次解除链接和清空](verification/XF07-held-aliases.md)、[最后两个硬链接和同名替换](verification/XF07-final-names.md)、[实时区整组释放](verification/XF06-released.md)、[普通区单段](verification/XF06-data-release.md)和[多段整组释放](verification/XF06-fragmented-release.md)、[按阶段选择](verification/CP02-methods.md)、[V5、内部日志和共享段](verification/M2-xfs.md)及[外部日志、传统实时区、目录与分片](verification/M3-xfs-devices.md)、[次级卷头](verification/M3-xfs-backup.md)和[截短卷](verification/M3-xfs-truncated.md)，[V4 和 V5 非稀疏布局](verification/M3-xfs-v4.md) |

- `allocation` 由 [usage.Provider](ALLOCATION.md) 接口声明，用 `--driver 名称 --inspect-allocation 起点:长度` 查询当前成员内的字节范围。`allocation_history` 需另外实现 `usage.Historian`。两者均不交付文件。
- `locate` 和 `multi_device` 分别从 `Locator`、`MultiDevice` 接口判断。前者允许在无分区表时查找卷起点，后者允许驱动声明独立成员需求。任一驱动仍可在允许的已重组逻辑卷上工作。
- `features` 来自可选的 [Describer](../pkg/fsdriver/features.go)。缺省表示未声明。`deleted` 表示有直接删除记录处理能力。`retained_snapshots` 表示可读保留版本，启用 `--include-live` 才能交付其当前可见对象。`merged_namespace` 表示能重建合并后的名字空间。`codecs` 仅列出该驱动会用的文件内容解码器。
- [远端校验脚本](../test/capabilities.py) 对照真实二进制的名称、版本、类型、方法及解码器，逐项检查开发文档。本表同步到构建的声明。[各项验证](../STATUS.md)另列成功样本及失败边界。未列为内建驱动的格式不得自动选中。

## 开发者按输入选接口

| 要解决的问题 | 复用入口 | 专有模块须交付的依据 |
| --- | --- | --- |
| 普通镜像、逻辑卷或带缺口的成员 | [Volume、Member、Exact、Block](../pkg/fsdriver/driver.go)，[存储图与来源](verification/M4-graph.md) | 几何边界和来源版本，明确盘面相对地址属于哪个成员 |
| 探测后首次打开 | [复用本次验证过的位置](PREPARED.md) | 共享驱动不得保留上次作业的缓存。从探测检查点重启时重新验证 |
| 比较多个位置的卷头 | [布局一致性检查](GEOMETRY.md)，含四类真实卷和独立校验 | 签名、版本、校验和与稳定字段由驱动决定。根和最新事务单独核实 |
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

[方法与样本索引](FS_METHODS.md) 把下面 75 项输入分别对应到现有公共接口、专有工作和已接入的测试。包含共享与叠加层、对象输入和访问方式，条目数不能当作磁盘驱动数。各行的反例是后续驱动进入验收前需要覆盖的最小问题。相同底层方法复用时，磁盘格式的校验条件仍由对应模块给出。

### 本地磁盘与移动存储

| 文件系统与依据 | 基础方法及专有解析 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [ext2、ext3、ext4](https://docs.kernel.org/filesystems/ext4/index.html) | 块组、位图、目录松弛区、[间接指针和 extent、内联](https://docs.kernel.org/filesystems/ext4/ifork.html)、[JBD2](https://docs.kernel.org/filesystems/ext4/journal.html) 版本 | inode 复用、未写入 extent、撤销事务、外置日志缺失 | 样本 · [ext4](verification/M2-ext4.md) 覆盖[ext2、ext3 与旧式组描述符](verification/ET-gdt.md)及[独立外置日志](verification/M3-extjournal.md)、[外部活动日志配对](verification/ET05-external-window.md)及[指定提交恢复](verification/ET05-external-replay.md)、[逐槽追溯截断](verification/ET05-per-inode.md)、[内部日志活动环](verification/M3-active.md)和[快速提交子集](verification/M3-fast-commit.md)，已核对根目录多轮改写。多目录和多叶仍待补 |
| [XFS](https://kernel.googlesource.com/pub/scm/fs/xfs/xfs-documentation/+/master/design/XFS_Filesystem_Structure/) | 大端字段、分配组、复合块号、短目录、数据叉、BMBT、反向归属及共享、独立日志或实时设备 | 共享中段无法认领时只输出两端。外部成员缺失不能退回数据设备同一偏移 | 样本 · [XFS v5](verification/M2-xfs.md)、[V4 短目录](verification/M3-xfs-v4.md)。[外部日志、部分目录页和传统实时区](verification/M3-xfs-devices.md) 已验证，[次级卷头和整组 0 损坏](verification/M3-xfs-backup.md)及[截短卷](verification/M3-xfs-truncated.md)已验证，分组实时区未接入 |
| [NTFS](https://learn.microsoft.com/en-us/windows/win32/devnotes/master-file-table) | MFT、扇区修正、序列号、[驻留与非驻留属性](https://learn.microsoft.com/en-us/windows/win32/devnotes/attribute-record-header)、runlist、名字、命名流、稀疏和压缩单元 | 父记录已复用、扩展记录断链、负增量、坏扇区、同名不同流 | 样本 · [单记录、命名流、LZNT1](verification/M2-ntfs.md)、[扩展记录和删除后跨段](verification/M3-ntlist.md)、[驻留](verification/NT05-linked.md)和[非驻留](verification/NT05-external.md)列表接续主文件表 |
| [FAT12 / FAT16 / FAT32、VFAT](https://academy.cba.mit.edu/classes/networking_communications/SD/FAT.pdf) | 变宽表项、簇链、短名与长名拼接、目录项删除和多个分配表 | 跨扇区 FAT12 表项、链成环、长名校验不符。链被清除后连续性只能推测 | 样本 · [双表、簇链和长短名字](verification/FS-fat.md)。仍需更广泛的代码页、已删目录和重建验证 |
| [exFAT](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification) | 目录项组、校验、簇位图、NoFatChain、有效长度和文件长度分离 | 连续文件无需 FAT 链，已分配但未初始化的尾部不能泄露旧字节 | 样本 · [主备区、连续及链式分配、位图、有效长度](verification/FS-fat.md)和[卷内重名](ORDER.md)。事务回放与厂商扩展仍需独立验证 |
| [ReFS](https://learn.microsoft.com/en-us/windows-server/storage/refs/refs-overview) | 副本、完整性流、共享区间、存储空间层分离。具体磁盘版本需要额外证据 | 不由产品功能说明推断页布局。未知版本只报告线索 | 需输入 · 版本化磁盘样本和可验证的页规格。已有区间、共享和修复证据可承接结果 |
| [HFS+ / HFSX](https://developer.apple.com/library/archive/technotes/tn/tn1150.html) | 目录与溢出树、资源叉、属性、硬链接、名字比较策略 | 数据叉相同而资源叉不同，规范化后同名的对象均保留 | 样本 · [HFS+ 和 HFSX 双叉、溢出树与线程反查](verification/HF-hfsplus.md)。按盘面精确名字验证，未实现 HFS+ 的完整 Unicode 比较规则 |
| [UFS1 / UFS2、FFS](https://raw.githubusercontent.com/freebsd/freebsd-src/main/sys/ufs/ufs/dinode.h) | 块、片段、直接与多级间接、不同指针宽度与代次 | 尾片段不能扩大到整块，相同位置不同代次分别记账 | 驱动可接 · 复用受检块号、切片、代次和树遍历保护。设备字节序和间接块单独实现 |
| [JFS](https://raw.githubusercontent.com/torvalds/linux/master/fs/jfs/jfs_xtree.h) | 从 inode 内根进入 extent 树，校验逻辑起点和物理范围 | 分隔项乱序、子页回指父页、重叠区间 | 驱动可接 · 复用受限树遍历和精确读取。目录树与数据树各用独立键规则 |
| [ReiserFS](https://raw.githubusercontent.com/torvalds/linux/v6.6/fs/reiserfs/reiserfs.h) | 区分目录项、树内数据和外置块，按对象和文件内偏移合并尾部 | 尾部重复、树内数据和外置块重叠、目录项版本错误 | 驱动可接 · 单独实现节点和项目头校验。映射可引用树页内的原始字节 |
| [MINIX](https://raw.githubusercontent.com/torvalds/linux/master/include/uapi/linux/minix_fs.h) | 按格式代别选择 inode、区域号宽度和间接寻址 | 区域号溢出、空洞、短读与自引用 | 驱动可接 · 位表、指针边界、空洞与循环保护可复用。不同代际单独建样本 |

### 写时复制、多设备与历史版本

| 文件系统与依据 | 必要的接口 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [Btrfs 磁盘格式](https://btrfs.readthedocs.io/en/latest/dev/On-disk-format.html) 和 [子卷](https://btrfs.readthedocs.io/en/latest/Subvolumes.html) | 先从系统块组引导，再按 chunk tree 映射逻辑地址到设备集合。树根、子卷、事务代次、共享和压缩 extent 独立建模 | 交换盘序、缺一个镜像、同 inode 跨子卷、快照共享部分区间、树块与代次不匹配 | 样本 · [RAID0/1/10、1C3/1C4、DUP、子卷、zlib、LZO 和 Zstandard](verification/BT-btrfs.md)和[副本冲突](REPLICAS.md)。仍需旧根筛选、BLAKE2b 和原生 RAID5/6 |
| [OpenZFS](https://openzfs.github.io/openzfs-docs/Basic%20Concepts/index.html) | pool、[vdev 树](https://openzfs.github.io/openzfs-docs/man/master/7/zpoolconcepts.7.html)、一致事务根、数据集、对象、块指针、压缩及校验链 | 摘要相同的克隆保留各自身份。坏副本与可用副本分别记证据，不能假设是 Linux MD | 驱动可接 · [分层块指针](POINTERS.md)在 18 组历史卷从提交根核对到池目录，含镜像、不同字节序和 LZJB。仍需 vdev、RAID-Z、数据集及文件解析 |
| [APFS](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf) | 容器共享空间、检查点、物理和虚拟对象、对象映射与事务号、卷及快照 | 同对象号在两个事务指向不同位置。损坏最新检查点时旧视图须注明时间点 | 驱动可接 · 两份新卷用[对象映射](OBJECTS.md)验证容器和卷两层转换。完整检查点、历史树、名称及文件恢复待做。加密卷只接授权可读来源 |
| [NILFS2](https://docs.kernel.org/filesystems/nilfs2.html) | 以检查点和段为入口解析历史映射 | 被回收的旧段不能与最新映射混合 | 驱动可接 · 三种块大小的初始 DAT 已用[对象映射](OBJECTS.md)读到根目录。多段、回收重定位、回放与文件恢复待做 |
| [VMFS](https://developer.broadcom.com/xapis/vmware-storage-policy-api/latest/vim.host.VmfsDatastoreOption.MultipleExtentInfo.html) | 先核实数据存储的成员与 extent，再把其中的虚拟盘交给镜像层 | 虚拟磁盘文件与内部来宾卷混用、成员误序 | 需输入 · 先补版本对应的磁盘规格、卷清单与样本。禁止按输入顺序盲拼 |
| [VxFS](https://www.veritas.com/content/support/en_US/doc/79662239-159001995-0/v6486505-159001995) | 按版本分离存储卷、文件系统和文件范围 | 版本不明、输入不完整时禁止宣称已解析 | 需输入 · 需要可验证的磁盘布局资料和配套样本，不能以存储产品的功能说明作为解析依据 |

### 闪存、只读镜像与光盘

| 文件系统与依据 | 必要的接口 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [F2FS](https://docs.kernel.org/filesystems/f2fs.html) | 检查点、节点地址表、段有效性、日志演进和内联 | 回收后同一节点移位，不跨检查点套用当前表 | 样本 · [F2FS 实测](verification/FS-f2fs.md)包含[选择检查点](CHECKPOINTS.md)、版本位图、节点和段日志、常规文件、内联及空洞。多设备、加密和删除历史未实现 |
| [UBIFS / UBI](https://docs.kernel.org/filesystems/ubifs.html) | 物理擦除块到逻辑擦除块的独立来源层，再读索引、日志和压缩节点 | 多份逻辑擦除块版本冲突、坏块和缺卷 | 驱动可接 · [闪存页](NAND.md)与 [UBI 静态及动态卷](UBI.md)均有样本，UBIFS 的节点、索引与日志仍需专有驱动 |
| [JFFS2](https://www.sourceware.org/jffs2/jffs2-html/) | 变长节点、版本和逻辑范围，截断时保留被更新前后的边界 | 截短后重新扩展，旧尾部不能自动复活 | 样本 · [大小端主数据区、普通与压缩节点](verification/FS-jffs2.md)，支持原始、RTIME、zlib 与 LZO 记录和[区间覆盖与截断](RANGES.md)。只记录有直接证据的末次删除，[三种离线采集布局](NAND.md)另验，未证明实际芯片纠错与回收后旧节点 |
| [YAFFS2](https://yaffs.net/sites/yaffs.net/files/HowYaffsWorks.pdf) | 对象、页标签和主数据区域分别取证，再按序号关联 | 缺少标签、校正情况不明、旧块与新块有同号页 | 驱动可接 · [分页、带外区与代次裁决](NAND.md)已验。标签编码、序号回卷、对象头、截断和删除仍由专有驱动核实 |
| [EROFS](https://docs.kernel.org/filesystems/erofs.html) | 压缩物理簇、尾部合并、块内起点和外部数据源 | 同一簇内的不同逻辑范围，缺外部 blob 时禁止补零 | 样本 · [平坦布局、内联、分块与独立数据源](verification/ER-erofs.md)。[完整与紧凑索引下的 LZ4、Zstandard 和 DEFLATE 多块簇](verification/ER-erofs.md)另验，未覆盖共享碎片和历史记录 |
| [SquashFS](https://docs.kernel.org/filesystems/squashfs.html) | 目录页、块长表、共享尾片、独立压缩与明文块 | 两个文件共享一个压缩单元，缺失只影响依赖该单元的文件范围 | 样本 · [元数据页](UNITS.md)和 [4.0](verification/SQ-squashfs.md) 的 gzip、LZ4、LZO、[XZ](verification/SQ-xz.md)、Zstandard、明文、空洞、硬链接与跨页索引已联调。其他编码与已删除对象未支持 |
| [CramFS](https://www.kernel.org/doc/html/latest/filesystems/cramfs.html) | 每页末端指针、明文或压缩数据、零长度空洞及字节序 | 验证尾指针倒退、直接块和末页短读 | 样本 · [FSID v2、启动区、移位根目录、两种字节序和逐页映射](verification/CR-cramfs.md)。仅普通文件，部分扩展指针依赖合成样本 |
| [ISO 9660](https://ecma-international.org/publications-and-standards/standards/ecma-119/) 和 [Linux 名称扩展](https://docs.kernel.org/filesystems/isofs.html) | 卷描述符、扇区、会话、目录与多段文件，保留 Joliet、Rock Ridge 等来源 | 同一正文多套名字，错误续段或会话互相污染 | 样本 · [三套目录按方法选择](verification/FS-iso9660.md)，支持单会话的 2048 字节块与连续目录记录表示的多段文件 |
| [UDF](https://ecma-international.org/publications-and-standards/standards/ecma-167/) 和 [Linux UDF](https://docs.kernel.org/filesystems/udf.html) | 先固定会话与逻辑分区，再解析文件项、虚拟映射和备用表 | 备用表或虚拟地址表缺失不可回退到同号物理块 | 样本 · [只读物理映射、短长分配描述符和嵌入内容](verification/UD-udf.md)。未支持虚拟、备用与元数据分区 |
| [ROMFS](https://docs.kernel.org/filesystems/romfs.html) | 头部、对齐、目录链、硬链接。正文没有独立校验和 | 条目回环、名字跨界、硬链接指向错误类型 | 样本 · [五种对齐、卷定位、硬链接和部分恢复](verification/RO-romfs.md)。仅已验证目录树中的普通文件 |
| [QNX6](https://docs.kernel.org/filesystems/qnx6.html) | 两份超级块按序号选定时点，分别读取 inode、位图和长文件名树 | 同号文件对应不同历史视图，旧名字与当前数据混用 | 驱动可接 · 固定检查点和分层指针，格式专用的未使用指针条件由驱动实现 |
| [ZoneFS](https://docs.kernel.org/filesystems/zonefs.html) | 来源必须保留分区几何和可读边界，识别对设备状态的依赖 | 仅有线性转储时无法凭空确定写指针 | 需输入 · 需来源声明 zone 类型、长度、容量和写指针。仅凭普通镜像不宣布完整恢复 |

### 叠加、共享与非传统输入

| 体系与依据 | 应在何处接入 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [OverlayFS](https://docs.kernel.org/filesystems/overlayfs.html) | [目录树合并](OVERLAY.md)。上层优先、whiteout、opaque、目录重定向、metacopy。名字、属性和数据提供者分别追踪 | 隐藏文件仍存在于下层。元数据在上而正文在下。缺层或重定向循环时不得越权追踪 | 样本 · [原生 ext4 层](OVERLAY.md)。支持单个受信上层与单个下层的已核实目录改名。其他后端需提供带属性的目录，文件数据重定向待验 |
| [OCI 镜像层](https://github.com/opencontainers/image-spec/blob/main/layer.md) | 先按清单顺序解释归档的增删，再应用目录合并。格式专用的 whiteout 标记在适配器归一 | 同一层新增项不能被该层针对下层的删除标记错误隐藏。禁止解包路径逃逸 | 样本 · [未压缩归档](OVERLAY.md)。压缩层另需有预算的可寻址归档视图 |
| [eCryptfs](https://docs.kernel.org/filesystems/ecryptfs.html) | 区分堆叠层的名字和原始存储。只接入已有授权且可读的上层副本 | 只有不可读的下层内容，不能交付为明文 | 需输入 · 需要已授权的可读视图及名称依据，不在引擎中尝试解锁 |
| [GFS2](https://docs.kernel.org/filesystems/gfs2/index.html) | 共享设备上的资源组、锁与各节点日志分别固定时点 | 节点日志缺失、未完成写入，不能把一个节点的顺序当成整个集群顺序 | 驱动可接 · [离线同步与先后关系](CUT.md)已用三份新卷日志头验证。仍需目录、资源组、恢复纪元和日志事务解析 |
| [OCFS2](https://docs.kernel.org/filesystems/ocfs2.html) | 共享卷、节点槽位、目录与各日志来源分开取证 | 缺一个节点日志，不能把未核实的卷当成已回放 | 驱动可接 · [离线同步与槽位关联](CUT.md)已用三份新卷日志头验证。仍需系统表、元数据和逐槽事务解析 |
| [Windows CSV](https://learn.microsoft.com/en-us/windows-server/failover-clustering/failover-cluster-csvs) | 固定集群共享卷副本，再交由相应 NTFS 或 ReFS 驱动 | 共享路径和后端卷混为一谈，采集期间有另一节点写入 | 需输入 · 需要时间一致的卷副本和后端规格。不能直接继承 NTFS 样本结论 |
| [CephFS](https://docs.ceph.com/en/latest/cephfs/) 和 [文件布局](https://docs.ceph.com/en/latest/cephfs/file-layouts/) | 从元数据时点取池、条带单元和对象大小，给定对象取出文件区间 | 同号对象来自错误的池、缺成员、混合不同快照 | 需输入 · 需要配套元数据和已授权对象版本目录。已验证[离线对象条带](INVENTORY.md)。CephFS 与 RBD 块镜像分别处理 |
| [HDFS](https://hadoop.apache.org/docs/current/hadoop-project-dist/hadoop-hdfs/HdfsDesign.html) | 用 NameNode 的 FsImage、EditLog 等证据还原命名空间与块顺序，核对块身份和版本 | 仅有 DataNode 块时可保留匿名内容，不能虚构路径 | 需输入 · 需给出同一时点的命名空间和块集合。块池、代次与副本信息不能省略。已核对[Hadoop 产生的六组校验记录](INVENTORY.md) |
| [Lustre](https://wiki.lustre.org/Introduction_to_Lustre) | 元数据目标中的文件布局关联对象存储目标，按条带还原区间 | 同名目标或不同快照的条带混入，缺一目标标明受损范围 | 需输入 · 需要一致的目标清单和对象内容。不能按 MD RAID 公式自行猜测 |
| [GlusterFS](https://docs.gluster.org/en/latest/Administrator-Guide/Setting-Up-Volumes/) | 先按卷定义区分分布、复制和纠删布局，再关联各 brick 的文件 | 同路径副本不同、节点离线、数据与元数据不同步 | 需输入 · 需卷拓扑、各节点只读副本与冲突依据，不能按先出现的副本覆盖 |
| [BeeGFS](https://doc.beegfs.io/latest/architecture/overview.html) | 关联元数据和存储目标，依据文件条带定义构造逻辑范围 | 单个目标只有局部字节，不能拼成任意完整文件 | 需输入 · 需要目标映射、版本和块集合。没有在线服务连接器 |
| [Ceph RBD](https://docs.ceph.com/en/latest/rbd/rbd-snapshot/) | 在文件系统下方固定块镜像及父快照，先构造可读逻辑卷 | 子镜像未覆盖、父快照缺失时不能补零 | 需输入 · 需要导出的完整镜像，或可独立核实的[父链](LINEAGE.md)、重叠长度和对象清单。不能用 CephFS 的目录解析代替 |
| [S3 对象版本](https://docs.aws.amazon.com/AmazonS3/latest/userguide/Versioning.html) | 按容器、对象键和版本 ID 保留内容与删除标记，按需生成展示路径 | 同键多个版本、删除标记与真实空对象、斜杠产生的同名展示 | 需输入 · 仅考虑已授权导出的[不可变清单](INVENTORY.md)和对象实体。不能从对象键推断真实磁盘目录或未启用的历史 |
| [NFS](https://www.rfc-editor.org/rfc/rfc8881.html) | 区分共享下的当前可见路径、服务器快照和后端存储 | 只读客户端不得宣称扫描服务端未分配区 | 需输入 · 历史备份、导出的文件集合或后端镜像，当前没有在线连接器 |
| [SMB](https://learn.microsoft.com/en-us/windows-server/storage/file-server/file-server-smb-overview) | 保留共享、服务端历史来源和可读流的边界 | 同一路径历史版本不同，未提供的流不能默认为空 | 需输入 · 需有授权的快照或备份，后端的 NTFS、ReFS 等另行识别 |
| [9P](https://docs.kernel.org/filesystems/9p.html) | 从已导出的名字与对象进入后端适配 | 路径映射和客户端可见性不足以证明物理块归属 | 需输入 · 需要共享服务背后的快照或离线输入，协议不提供通用删除空间 |
| [FUSE](https://docs.kernel.org/filesystems/fuse/fuse.html) | 先识别用户态实现和实际持久化后端 | 挂载点类型不足以推断同一磁盘格式 | 需输入 · 按实际后端决定可用接口，离线引擎不执行第三方挂载代理 |
| [tmpfs](https://docs.kernel.org/filesystems/tmpfs.html) | 内存文件与既有备份分别取证 | 只有普通磁盘副本不能据此保证历史内存内容可读 | 需输入 · 需要已留存且可读的内容与元数据，暂无内存转储适配 |
| [procfs](https://docs.kernel.org/filesystems/proc.html) | 只消费授权导出的历史记录，保留记录时点 | 动态内核条目不能当作存在过的磁盘文件 | 需输入 · 无通用的离线删除记录，不对本机活动内核做枚举 |

### 其他本地格式和专用输入

| 文件系统与依据 | 必要的接口 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [Classic HFS](https://docs.kernel.org/filesystems/hfs.html) | 旧式卷头、目录、数据叉与资源叉各自建流 | 本地编码和显示名冲突、仅资源叉有数据 | 驱动可接 · [按字节记录和指定权重](ORDER.md)。已核对 Mac Roman 和目录样本，仍需旧卷结构、字符集证据及实际驱动 |
| [bcachefs](https://bcachefs.org/Snapshots/) | 按快照祖先查询同键记录，成员位置和副本分别留证 | 子快照删除记录阻止继续从祖先补入同名文件 | 驱动可接 · [固定祖先与按键遮蔽](LINEAGE.md)可用。还须解析盘面树、分裂区间与副本，不按快照号大小选父版本 |
| [HAMMER2](https://www.dragonflybsd.org/hammer/) | 卷和伪文件系统根、块引用、可变尾块与快照 | 尾块和正文长度不等，克隆同源但版本不同 | 驱动可接 · 复用版本、受检范围和共享映射。专有块引用必须校验 |
| [BeFS](https://raw.githubusercontent.com/torvalds/linux/master/fs/befs/befs_fs_types.h) | 将分配组号、起点与长度换成区间，处理直接、间接和双重间接记录 | 跨组溢出、重复指针和尾部未满块 | 驱动可接 · 可用受检区间和循环检测，专用流字段和目录键由驱动核实 |
| [OMFS](https://docs.kernel.org/filesystems/omfs.html) | 校验元数据头、目录和多段区间表，分别处理表尾与下一张表 | 链回指、末尾统计项被当作正文、表项越界 | 驱动可接 · 精确读取与区间映射可用，格式特有的结束标识单独验证 |
| [virtio-fs](https://docs.kernel.org/filesystems/virtiofs.html) | 来宾端只持有授权的共享路径 | 来宾不能从共享目录枚举宿主未分配空间 | 需输入 · 服务端历史或后端只读副本。协议本身不提供完整盘面 |
| [DAX](https://docs.kernel.org/filesystems/dax.html) | 先确定持久内存已取得一致副本，再按其文件系统解析 | 复制期间发生并发写入 | 需输入 · 访问方式与磁盘格式分开，需来源的持久性和一致性条件 |

### 嵌入式、历史卷与专用系统的补查

本轮以 [Linux 文件系统目录](https://docs.kernel.org/filesystems/index.html)、[UFS Explorer 的范围说明](https://www.ufsexplorer.com/ufs-explorer-professional-recovery/) 和 [R-Studio 的声明](https://r-studio.com/)筛选容易漏掉的输入，再回到格式文档确认。也包括旧设备迁移中仍可能遇到的格式。列出一种格式只表示审查了它对框架的要求。商业产品宣称支持与 DRE 实测是两种证据。

| 输入 | 核心结构 | 必测反例 | 接入判断与缺口 |
| --- | --- | --- | --- |
| [HPFS](https://raw.githubusercontent.com/torvalds/linux/master/fs/hpfs/hpfs.h) | 按扇区定位文件节点、分配树、目录节点和代码页 | 分配树环、代码页不同导致显示同名 | 驱动可接 · 目录和分配树需验证自己的键界限和节点身份 |
| [QNX4](https://raw.githubusercontent.com/torvalds/linux/v6.12/include/uapi/linux/qnx4_fs.h) | 区分 inode 的第一段、扩展块链和目录链接 | 正反链不一致、扩展块总长度溢出 | 驱动可接 · 扩展块签名、链接身份和字段界限。不能套用 QNX6 的根选择 |
| [System V / Xenix](https://raw.githubusercontent.com/torvalds/linux/v6.12/include/linux/sysv_fs.h) | 区分超级块布局、数值字节序及旧式地址宽度 | 相同字节被解释为不同块号、间接块回环 | 驱动可接 · 每种卷头、地址表示和目录规则分别确认 |
| [SCO BFS](https://raw.githubusercontent.com/torvalds/linux/v6.12/include/uapi/linux/bfs_fs.h) | 按起止块与末字节确定连续文件，先核对卷状态 | 将末字节当长度，截断末块或多交付整块 | 驱动可接 · 连续区间和目录边界。不可与 BeFS 混用 |
| [Acorn ADFS](https://docs.kernel.org/filesystems/adfs.html) | 从磁盘记录和分配图恢复分段地址及目录 | 跨区域的同片号、缺图页和文件名变体 | 驱动可接 · 盘面变体、分配图、碎片号和目录校验 |
| [Amiga OFS / FFS](https://docs.kernel.org/filesystems/affs.html) | 按变体解释分区、块头、目录散列表与文件段 | 把旧式数据头当正文，目录桶指针循环 | 驱动可接 · 数据块有效范围、块校验和旧式名字。与 BSD FFS 区分 |
| [littlefs](https://github.com/littlefs-project/littlefs/blob/master/SPEC.md) | 元数据对、修订号、提交校验、内联文件与 CTZ 跳表 | 损坏的末次提交、计数器回卷、共享前缀 | 驱动可接 · 专有提交链、目录搬移与从尾部回查的 CTZ 寻址 |
| [SPIFFS](https://docs.espressif.com/projects/esp-idf/en/stable/esp32/api-reference/storage/spiffs.html) | 按设备配置恢复逻辑页、对象索引、文件名和正文 | 扁平名字里的斜杠被误解为可授权父目录 | 驱动可接 · 页和块几何、对象索引、失效标记。不能假设有真实目录 |
| [NetWare 传统卷 / NWFS](https://www.novell.com/documentation/nw65/stor_trad_fs_nw/data/h6k64k91.html) | 先按卷段和成员重建逻辑卷，再解释目录和数据 | 卷段缺失或同名目标顺序错误 | 需输入 · 需要一致的卷段顺序、对应版本的盘面规则和目录证据 |
| [Novell NSS](https://www.novell.com/documentation/nw6p/nss_enu/data/hut0i3h5.html) | 区分存储池、逻辑卷、快照及命名空间 | 把相邻的池空间拼为同一个卷 | 需输入 · 需明确池和卷的元数据、成员、版本和专有结构，不与 NWFS 混用 |
| [IBM Storage Scale / GPFS](https://www.ibm.com/docs/en/storage-scale/6.0.1?topic=clusters-create-storage-scale-network-shared-disks-nsd) | 按集群元数据识别 NSD 的角色、故障域和副本 | 只剩数据盘、同一存储被两个节点多次列出 | 需输入 · 需一致集群配置、描述符和匹配的元数据及数据视图，节点数不能作为独立副本数 |
| [ONTAP / WAFL](https://docs.netapp.com/us-en/ontap/concepts/snapshot-copies-concept.html) | 从已导出的卷及快照按时点绑定共享内容 | 卷副本同名不同代、快照指向仍共享的范围 | 需输入 · 需已授权的快照导出或明确的专有布局和成员证据 |
| [JuiceFS](https://juicefs.com/docs/community/architecture/) | 将元数据引擎导出的文件、分片与对象版本关联 | 合并后的 slice 与旧对象混用，覆盖边界有缺口 | 需输入 · 需同一时点元数据、分段关联和对象清单。压缩或其他变换另验 |
| [OrangeFS](https://docs.kernel.org/filesystems/orangefs.html) | 以文件句柄关联元数据、数据对象和分布规则 | 只有某一节点数据时冒认整文件 | 需输入 · 需目录、句柄、分布函数与服务器对象的离线导出 |
| [AFS](https://docs.kernel.org/filesystems/afs.html) | 按 cell、卷和文件身份区分只读副本与可变视图 | 缓存缺页或旧版本被当作整卷 | 需输入 · 需卷导出或有版本和覆盖范围的缓存清单 |
| [Coda](https://docs.kernel.org/filesystems/coda.html) | 从离线客户端缓存、文件标识和版本证据组合候选 | 离线修改与服务端当前版本直接合并 | 需输入 · 需相同时间范围的缓存证据和文件身份，分支待人工核实 |
| [LTFS](https://www.snia.org/tech_activities/standards/curr_standards/ltfs) | 把带分区、索引代次、记录位置和文件 extent 分开 | 索引落后于数据、文件标记间断或多次追加 | 需输入 · 需保留磁带分区、块号和记录边界的离线采集及有效索引 |
| [AUFS](https://aufs.sourceforge.net/aufs.html) | 转成独立目录层后处理分支顺序、白化项和跨层硬链接 | 隐藏文件泄露为当前可见文件，伪链接指向错误分支 | 需输入 · 需要分支清单和本格式标记，不能直接套用 OverlayFS 或 OCI 的解码器 |
| [Android sdcardfs 与共享存储](https://source.android.com/docs/core/storage/sdcardfs-deprecate) | 区分共享路径、用户视图与后端文件系统 | 将受限用户视图当成整卷，错配不同用户目录 | 需输入 · 需已授权的用户、视图与后端对应关系。底层可见时另走实际文件系统 |
| [MinIO 对象存储](https://min.io/docs/minio/linux/operations/concepts/erasure-coding.html) | 按对象版本、纠删组、分片号及对应校验信息恢复 | 拿其他写入代次的分片凑数 | 需输入 · 需各版对象的布局、足量同代分片和完整性依据。仍需专有纠删码实现 |

## 与块设备层的边界

[卷、镜像、归档与证据输入](SOURCES.md)单列于文件系统矩阵之外，覆盖商业工具另列的虚拟磁盘、取证输入和磁带归档。

- [GPT 与 MBR](https://uefi.org/specs/UEFI/2.10/05_GUID_Partition_Table_Format.html)、[Linux MD](https://docs.kernel.org/admin-guide/md.html)、LVM2 [传统快照](https://docs.kernel.org/admin-guide/device-mapper/snapshot.html) 和 [精简池](https://docs.kernel.org/admin-guide/device-mapper/thin-provisioning.html) 在文件系统之前生成只读卷视图。[Btrfs 接入实验](verification/BT-btrfs.md)和 ZFS 自身的跨设备布局由专用模块解释，可复用范围和冗余读取。
- [QCOW2](https://www.qemu.org/docs/master/interop/qcow2.html) 已提供[受限的只读虚拟盘视图](QCOW2.md)，处理父链、零区间和版本。父文件必须在来源白名单内。镜像内部的路径不能触发任意文件或网络访问。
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
