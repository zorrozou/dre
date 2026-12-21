# 进度与交接

> 2026-12-21　首次小镜像恢复联调通过。实验版，尚无正式发布。M2 四类单卷路径已初步联调。正在进行原工具对照和通用底层能力开发。

[文件系统扩展评审](docs/FILESYSTEMS.md) 已按盘面、版本、成员、目录层和证据来源梳理通用基础方法。[驱动开发指南](docs/DRIVER_GUIDE.md) 和 [教学模块](examples/tinyfs/tinyfs.go) 已可用。[外部模块验收](docs/verification/M2-drivers.md) 覆盖仓库外编译与恢复、重放、多成员只读映射、[复合键与多版本索引](examples/trees/trees_test.go)、目录层和[压缩切片](docs/UNITS.md)反例。

## 接手入口

- 先查 [续作指南](docs/RESUME.md)、[任务图](docs/ROADMAP.md)、[开发分支](https://github.com/zorrozou/dre/pulls) 和 [未决项](https://github.com/zorrozou/dre/issues)。
- 从某次验证过的提交恢复时，先核对新增提交及配置变化。只在授权的远端运行 `DRE_REMOTE_LAB=1 scripts/verify.sh`。原复合样本额外指定 `--fixture`，未提供时只跑公开语料。
- [M1 验证记录](docs/verification/M1.md) 对应 `88e17b6`，包含五组 CLI 用例、进程中断、构建矩阵、实物比对与未验项。[PR #2](https://github.com/zorrozou/dre/pull/2) 汇总变更。

## 当前证据

| 范围 | 已做 | 待补 |
| --- | --- | --- |
| M0 · BA01、EN01 | 已核对三套工具版本与入口。远端 Linux amd64 已具备 Go、Python、文件系统造样工具 | 逐项运行历史行为，Windows、macOS 原生环境及商业工具许可 |
| M0 · CT01、CT02、QA01 | 普通文件 API、范围、映射视图、短读与缺口、独立判分规范 | 多成员、快照、压缩单元、对象代次与盲评 |
| M1 · QA02、FC01、VL01、CA01 | 原件与独立封装样本的 A 至 E 五组联调通过，按来源保留重叠证据 | 复杂嵌套与多尾消歧，补齐历史格式规则 |
| M1 · PL01、IO01、CM01、JB01、EX01、RU01 | 单文件授权、断点、CLI、分段交付、复读、16 组进程中断通过 | 真实断电、设备故障、大规模索引与跨平台实机，不能外推为生产通过 |

- [RU02、VL02、FC02 第一批](docs/verification/M2-carving.md) 已验证双格式独立开关及共享扫描。多个分片合并仍在后续范围。

- [ET01 / ET02 单驱动](docs/verification/M2-ext4.md) 已验证普通 ext 镜像、保留映射的删除和 Linux 内核删除后的 JBD2 历史取证。完整历史日志与原工具对照仍待补齐。

- [NT01 / NT02 基础流](docs/verification/M2-ntfs.md) 已通过 512 与 4096 字节扇区、Linux NTFS3 误删、命名流、别名、序列、分配冲突和 MFT 镜像回退。Windows 样本和复杂属性未测。

- [XF01 / XF02 单卷与共享区间](docs/verification/M2-xfs.md) 已测内核删除、内部日志、改名、硬链接、共享中段、稀疏 BMBT、日志及组头损坏。V4、跨记录历史与外部设备仍待补。

- [DI01 分区视图与找卷](docs/verification/M2-partition.md) 已测 MBR、EBR、GPT 主备、错位、截短、冲突、单分区恢复与三类无表卷的定位。

- [IT01 联合验收](docs/verification/M2-joint.md) 已验证 XFS 和 Lucene 同一误删原件。两路证据共用一次交付，格式校验冲突明确标记。无证据的目录归属不传播。

- [BA02 首批同镜像对照](docs/verification/M2-baseline.md) 6 组 18 次运行，16 项原件或区间。历史正确并集 14，DRE 15，缺少一个可确认空文件。路径树、诊断、内嵌件展示和覆盖率仍需补齐。

- [VL03 内嵌件](docs/verification/M2-carving.md) 已区分外层和内嵌范围，可选择仅把外层写出，保留所有命中。

- [IX01 分配与历史复用](docs/verification/M3-usage.md) 已修复 ext4 和 XFS 的二次释放混入问题，五轮内核逐块对照通过。没有历史证据时仍无法排除覆盖。异格式占用探测另列 IX02。

- [MP01 多来源作业](docs/verification/M4-graph.md) 支持按已知参数组合切片、顺序分片、等宽条带。成员与逻辑范围的缺口分别验证，两成员条带经 GPT 选区后 ext4 和 Lucene 共享交付通过。见 [配置](docs/STORAGE.md)。[双盘驱动示例](examples/pairfs/pairfs.go) 已从独立模块验证多成员角色、卷和代次、错盘、缺口、授权及续跑。

- [MD01 成员检查](docs/verification/M4-md.md) 已核对四种版本、三盘乱序和 14 个异常情形。识别不代表能读取阵列正文。见 [Linux MD 操作](docs/MD.md)。

- [MD02 条带和镜像](docs/verification/M4-md.md) 已验证等长和两种非等长 RAID0、缺槽、同代镜像互补与字节分歧，以及 RAID0 至 GPT 分区文件的全链路。

- [MD03、MD04 校验重建](docs/verification/M4-md.md) 已核对 20 种布局的 184 个整卷结果。两份校验盘可在指定四盘样本上重建 GPT、ext4 与已删文件。脏阵列、第三处损坏和校验矛盾单独验收。

- [MD05 副本映射](docs/verification/M4-md.md) 已核对 near、far、offset 在内的 10 套几何，112 次整卷与缺口比对。覆盖 S17、S27 的合成介质和跨条带雕刻。

- [MD06 同步和重排](docs/verification/M4-md.md) 已核对可用同步前缀和同级 RAID5/6 重排，包括增减槽位、正反向、移动数据位置和不确定区间。其余过渡类型仍受限。

- [MP01 分段地址表](docs/verification/M4-graph.md) 供文件系统和块设备层复用，第三个[仓库外示例](examples/sections/sections_test.go) 已编译运行。

- [LV01 卷组识别](docs/verification/M4-lvm.md) 已由 pvck 交叉验证标签、回绕记录和第二元数据区。覆盖历史、离线备份和 24 组冲突及异常。见[使用说明](docs/LVM.md)。

- [LV03 传统快照](docs/verification/M4-lvm.md) 已按表项区分写时复制区和原卷。同号同名 ext4 文件的两个版本分别核对，缺盘 RAID5 重建贡献保留。

- [LV02 基础卷](docs/verification/M4-lvm.md) 已核对线性段、跨三块 PV 的条带参数变化、局部缺盘、独立卷、外部版本和双盘条带至 GPT、ext4、Lucene 的交付。

- [LV04、LV05 精简池](docs/verification/M4-lvm.md) 已核对 264 设备索引、映射和分配位图损坏、外部原卷、四个同号版本与丢弃后的历史缺口。算法更新为 `recovery/5`，需重新生成旧计划。

- [IT02、IT03 跨层](docs/verification/M4-graph.md) 已核对缺盘 RAID5 至精简快照上的四条路径，另测旋转校验的基础逻辑卷、XFS 历史名字以及仅 P、Q 盘的 NTFS。各条路径增加 73 字节校验读错有独立范围判分。

- [MP02 公开组合和溯源接口](docs/STORAGE.md) 已验证 [OpenGraph、Trace](pkg/layout/graph.go)、分区到成员的完整地址链、校验行及错误回调。见[第五个仓库外示例](examples/trace/trace_test.go)。

- [BT01 多成员根树](docs/verification/BT-btrfs.md) 已在单盘 DUP、双盘 RAID1、子卷与故障样本上验证。[BT02 文件交付](docs/verification/BT-btrfs.md) 通过单盘双校验算法、目录限定与损坏分片实测。[BT03 内核快照](docs/verification/BT-btrfs.md) 已通过双盘 RAID1、RAID0、多级树、缺盘和版本隔离，`btrfs/3` 需要重新计划使用这个驱动的作业。已释放旧根未搜索。后续跟踪 [#31](https://github.com/zorrozou/dre/issues/31)。

- [OV01a 目录合并](docs/OVERLAY.md) 已验证 Linux 与 OCI 两套标记、隐藏与缺层、元数据和正文分离。[第六个仓库外示例](examples/overlay/overlay_test.go) 通过。

- [OV01b 原生 OverlayFS](docs/OVERLAY.md) 以 Linux 实际挂载目录为对照，在卸载的 ext4 镜像中核对 9 名 8 件、5 个遮蔽项和同名异代拒绝。支持范围见对应章节。

- [OV01c OCI 归档](docs/OVERLAY.md) 已在原成员位置读取 USTAR、PAX 和 GNU 长名。核对 8 名 7 件、DiffID、头损坏和局部缺区。`overlay/2` 需要为旧 overlay 作业重新计划。

## 下一批可独立推进

1. CP02、XF07 继续阶段选择、导出目录和别名。尚未证明与旧工具及商业产品功能等价。
2. ET04 继续验证提交边界、撤销、覆盖与原件摘要。FS03 重点验证检查点和多副本。MP01 继续阵列与卷发现、冗余和冲突判断。
3. 补齐任务分片、旧格式规则、编码变换、大规模索引和阵列快照。

- [TR01a 压缩单元](docs/UNITS.md) 已核对跨成员切片、七组中断、完整输入追踪和重新交付校验。独立示例增至 7 个。

- [TR01b Btrfs 压缩](docs/verification/BT-btrfs.md) 已核对单盘 5 件、双盘快照 18 件和两个副本的互补读取。同一坏单元损失快照 131072 字节、当前版 118784 字节，单独改写的片段仍可交付。

- [TR01c / NT04 NTFS 压缩](docs/verification/M2-ntfs.md) 已用四种簇大小、混合分配、138916 字节内核删除、分散输入及复用反例验证。`ntfs/2` 需重新生成计划。该轮未含多记录属性列表，见后续 NT04a。

- [FS01a 适用范围](docs/FILESYSTEMS.md) 首轮逐行核查 31 组文件系统及输入方式。`dre capabilities --details` 和 `eng.Describe()` 可在选盘前查询。远端首次校验 7 个内建驱动的声明与文档一致，覆盖旧注册、第三方未声明、实例隔离和默认格式兼容。

- [FS01b 定宽表与簇链](docs/CLUSTER.md) 已完成 1 至 64 位、两种位序、跨页缺失、循环、分配冲突、有效长度和第 8 个外部示例。[NTFS 位图](docs/verification/M2-ntfs.md) 隔离单个坏字节，`ntfs/3` 需重新计划。

- [FS01c FAT12、16、32 和 VFAT](docs/verification/FS-fat.md) 已通过三套内核镜像、双表、长名和删除实验。每份均为存活 27 件、删除完整 2 件、已清空链 1 件只交付首簇。已登记 `fat/1`。

- [FS01d exFAT](docs/verification/FS-fat.md) 已验证两种扇区、位图、有效长度、主备引导、连续与碎片分配。两份镜像各 30 件、57859 字节。已登记 `exfat/1`。目录项校验通过仍需验证内容，未覆盖事务恢复。

- [FS01e、IX02 公开占用接口](docs/ALLOCATION.md) 已覆盖五种当前卷读法、19 个作业和[第九个外部示例](examples/allocation/allocation_test.go)。历史证据见下方。

- [IX02 分配历史](docs/ALLOCATION.md) 在 `--allocation-history` 下保留 ext4 JBD2 与 XFS 内部日志事件。以删除前 FIEMAP 复核 1024 和 6144 块，二次占用后又释放的 512 和 3072 块全部定位。对历史未知独立标记。

- [IX02 删除项位置](docs/ALLOCATION.md) 已增加 FAT32、exFAT、NTFS 证据，保留时间不可比标记。FAT32 双表及主备结构反例、exFAT 4231 字节有效长度、NTFS 4 个压缩输入簇均通过。

- [FS01e.3、IX02 旧文件风险定位](docs/ALLOCATION.md) 已在五种重格式化后的新卷上验证。`--prior-file` 接受已知映射，当前空闲但已被写过的 48619 字节独立对照全部命中，保留块级和字节级精度差异。无交付。旧几何、旧名单自主发现与交付按 ET06 继续。

- [FS02a、ET03 选择方法与孤儿文件](docs/verification/M3-orphan.md) 已合入 `ext4/4`。两种名单、内联、间接指针四组冻结镜像每组精确恢复 164697 字节。第十个[外部开发示例](examples/methods/methods_test.go)并发验证方法隔离。旧 ext4 计划须重建。日志回放和残留叶另验。

- [FS02b、ET04 历史索引页](docs/verification/M3-history.md) 已加入 `ext4/5`，旧计划须重建。单叶、双叶和一至三重间接块通过。历史查询 [第十一个外部示例](examples/history/history_test.go)和 75 万次随机输入对照通过。修正 normal 和 journal 单独匹配已确认孤儿的范围。9 组 62 次同镜像对照，旧工具正确原件并集 17，DRE 默认 21，未遗漏。三份块对齐残片按位置另验。

- [FS02c、ET03 残片](docs/verification/M3-fragments.md) 由 ext4/6 显式扫描无主叶。第十二个外部示例验证原偏移、分片授权和去重。与旧版的三份候选按区间核对，400 段共 1634570 字节一致，另有 3830 字节越过原文件结尾。多叶重组、自动裁尾、强制全盘扫描待做。

- [FS02d、ET08 原始名字节](docs/NAMES.md) 六种镜像 15 份计划，验证正常 Unicode 名、原始字节、同形标签碰撞和硬链接授权。第十三个仓库外示例及 50 万次随机输入通过。卷专用比较表、OEM 编码与原生 Windows 待验。

- [FS02f、ET08、XF07 按层查询](docs/TREE.md) 已核对 172 路别名、两个子卷、历史提示、联合交付和断开来源后的分页。三轮静态计数，在四种指定目录任务中比完整 JSON 少输入 53.0%–97.5%。没有外推到整单费用。当前只读已提交作业，尚未物化原目录。

- [FS02g、CP02a 清单与选择](docs/SELECTION.md) 已核对 NTFS 双流、XFS 删除及 Btrfs 三重同号。只读清单可省略输出目录。重放对照元数据，来源身份变化停止，实际交付仍需整卷指纹。可在建计划时选择保存索引。

- [FS02h、CP02b 索引复用](docs/INDEX.md) 五组比较中，首次正常恢复附带建索引额外源盘读取均为 0。下一次复用分别少读 61968 至 67172352 字节，重新核对内容和权限。单独建索引的成本与局限在同页列出。

- [FS02e 压缩元数据](docs/UNITS.md) 已有只读页、实际解码长度、证据、预算和共享缓存。14 份仓库外示例，专项竞态和 30 万次随机输入通过。格式特有的头与跨块规则由驱动验证。
- [SQ01 SquashFS](docs/verification/SQ-squashfs.md) 已接入 4.0 gzip 和明文块，五种打包方式、522 对象跨页清单、选取三件 8446868 字节、共享尾片损坏与 XZ 拒绝通过。当前校验 10 项驱动声明和 33 组输入。只验证 Linux 上的存活文件。
- [ET04b 及 FS03a](docs/verification/M3-history.md) 已接入公共日志环，ext4/8 在序号之外验证物理连续性、有界空提交、转义和撤销。真实日志原件加两类正向变体、五类断链反例、百万次游标对照、9 组 62 次旧工具复验。接下来按已知原件摘要定向选择。
- [ET04c 与 FS03b 原件摘要](docs/SELECTION.md) 已接入 `--match-sha256`，比较授权内完整对象，明确未命中、重叠副本和独立副本。三组相同交付均未增加源盘读取。Btrfs 同名版本、空文件、残片和中断后的复核已测。
- [FS03c.1 检查点与对象地址](docs/CHECKPOINTS.md) 已接入 btrfs/5，主备落后一代、同代分歧、旧视图地址隔离及 60 万次乱序选择验证。现有 15 个仓库外示例。
- [FS03c.2 F2FS](docs/verification/FS-f2fs.md) 已验证 `PairTable`、两种内核布局各 36 件 17084664 字节、9 GiB 稀疏双重间接清单、旧版本隔离和 50 万次目录输入。该轮核对 11 项驱动声明、33 组输入。只限单设备正常卸载的存活常规文件。
- [FS03d 副本验证](docs/REPLICAS.md) 已接入 btrfs/6 的树页、普通数据和压缩输入扇区。支持按整页保留缺失、错误、无校验与冲突依据。50 万次正反顺序、竞态、错误代次、错位和同代分歧均已验。有 16 个仓库外示例。
- [FS03e.1 / ET05a 外部日志](docs/verification/M3-extjournal.md) 用 ext4/9 绑定独立 JBD2 附件。1、2、4 KiB 块每组找回三件 47966 字节，九次逐件比较与旧工具均正确。已验证错配和缺失降级、占用历史、RAID1 组合。
- [ET08c 小目录历史名](docs/verification/M3-extjournal.md) 已在 ext4/10 通过三种布局。改名后两条硬链接、独立提交时点、越界、父目录代次和出生时间、授权隔离与 50 万次随机输入均通过。
- [FS03e.2 / S25b / S43](docs/verification/M4-graph.md) 已验证同一组 PV 上的不同 LV。单 PV、MD RAID1、双 PV 反向条带各交付三件 47966 字节。日志换成同 UUID 的早期版本后拒绝旧断点和索引。
- [XF06a / XF07b / FS03e.3a 外部 XFS 日志](docs/verification/M3-xfs-devices.md) 已在正常卸载、异常停机和同卷组的两个 LV 上分别恢复 50 件 2553825 字节及 50 条路径。两种有日志样本与旧工具逐项一致。无日志的估算结果见下方 XF04a。实时区见 XF06b。
- [FS03f 部分元数据页](docs/DRIVER_GUIDE.md) 分离可验证字段与未知区间，XFS 块目录和公共读页各 50 万次随机输入，第 17 个[仓库外示例](examples/buffer/buffer_test.go)。
- [XF04a / XF05a / FS03g](docs/verification/M3-xfs-devices.md) 无日志 XFS 旧映射和公共尾零估算。50 份分片覆盖全部 2553825 个原件字节，估算与旧工具同样命中 49 件，少 1 字节的反例已保留。
- [XF06b / FS03e.3b / S28](docs/verification/M3-xfs-devices.md) 传统 XFS 实时区、独立成员的当前占用和历史认领。两成员、三成员和同一卷组的三个 LV 各 40 件 10660820 字节与 40 条路径。混合 16 KiB 实时区缺盘时主卷 9137 字节独立可读。已接入[位图遍历](docs/CLUSTER.md)，第 18 个[外部示例](examples/bitmap/bitmap_test.go)。
- [FS04a 输入摘要](docs/MEMBER_CHECKS.md) 已在 GPT、双成员条带、非零起点、独立附件和 XFS 实时区验证。32 MiB 卷完整恢复新增读取 0，清单和分配查询指定该成员后增加 32 MiB。等大错误附件在驱动探测前被拦截。
- [FS04b 方法与样本索引](docs/FS_METHODS.md) 逐项核对 55 项输入和 22 个公开入口。10 项有部分端到端样本，对应 9 个文件系统或叠加驱动。另 12 项可写驱动、12 项需补共用层、21 项需输入或格式资料。检查器核对公开声明、示例、实际注册名称和样本回归入口。
- [FS04c 驱动验收](docs/DRIVER_CHECKS.md) 九个内置驱动的 152 个对象、25 次游标重开及批量变化通过。第 19 个[独立示例](examples/conformance/conformance_test.go)验证原件、空文件和全缺的批次。22 种故障驱动行为、并发和 50 万次路径输入已验。续段见下方 FS04d。
- [FS04d / NT04a / NT05a / S26](docs/verification/M3-ntlist.md) `ntfs/5` 已验证 45、92、142 条流、五段记录、四条记录的稀疏文件删除前后各 3403776 字节，以及 RAID6 只剩 P 与 Q。第 23 个[公开方法](docs/PARTS.md)与第 20 个[仓库外示例](examples/parts/parts_test.go)。下一步补系统表引导、组合压缩损坏和跨格式的后续记录。
- [FS05a 双向叶链与根索引](docs/DRIVER_GUIDE.md) 已实现[结构遍历](pkg/btree/linked.go)。23 种结构和预算异常、50 万次随机输入、32 轮竞态检测及第 21 个[仓库外示例](examples/linked/linked_test.go)。公开方法增加到 24 个，格式本身仍需独立的目录和名字规则验证。
- [HF01 / FS05b / FS05c](docs/verification/HF-hfsplus.md) 已接入 `hfsplus/1`。HFS+ 两种块大小和 HFSX 各两组，共六组镜像。双叉各 37 段、两种 Unicode 表示、大小写、缺段原位交付和块归属已单独验收。只限无日志存活样本。当前共 55 项输入，11 项部分有样本，10 个文件系统或叠加驱动。原工具下一组对照从 #13 的文件雕刻入口推进。
- [FC03a 按内部长度雕刻](docs/verification/M3-lengths.md) 已覆盖 BMP、静态 WebP、PCM WAV、SQLite 主库和 ISO 镜像。16 份原件 636883 字节，两种摆放分别对照旧工具六种配置，原有正确交付均保留。结构与校验和分级，默认授权不扩大。后续补头尾、压缩流和其他长度规则。
- [FS06a 文件分配冲突](docs/CLAIMS.md) 已验证 65536 条密集引用，50 万次随机输入各按正反序对照独立逐对算法。HFS+ 接入前后的六组输出一致。已登记 25 个公共入口和 22 个可在独立模块复测的示例。
- [FS06b / FS06c ISO 9660](docs/verification/FS-iso9660.md) 单会话只读主目录、Joliet 与 Rock Ridge。13 件样本覆盖三段文件、三盘条带和缺口，另一组每套目录各 86 件 77888 字节。55 类中 12 类有部分样本，11 个文件系统或目录层驱动、7 个雕刻驱动。11 个实测卷的接口检查共 255 个对象、39 次重开。
- [FC03b 图片边界](docs/verification/M3-images.md) 已测试 JPEG、PNG、GIF。19 件合计 237147 字节，在对齐和错位镜像均逐件相同。旧工具对齐时交付 15 件完整原件与 4 个前缀。登记表 F001–F006 仍按变体分别验收，结构通过不保证像素解码。现有 10 个显式可选雕刻驱动。
- [FS07a.1 多代区间覆盖](docs/RANGES.md) 通过逐字节模型 50 万次随机输入、16 轮竞态、最大 64 位有符号长度、32768 段与超限。第 23 个独立示例与 27 个公共方法。55 项中 12 项有部分样本，12 项可开始接驱动，10 项需补共用层，21 项依赖特定输入。下一步在 JFFS2 验证多次写入和受损节点。
- [FS07a.2 JFFS2](docs/verification/FS-jffs2.md) 首个区间覆盖使用者，支持普通、zlib、RTIME 和显式零段。大小端各 4 组工具镜像每组 54 个文件、55 条路径、295805 字节，另有自建删除、乱序写入、双盘条带与损坏。55 项中 13 项具备部分样本，共 12 个文件系统或目录驱动和 10 个雕刻驱动。下一步 FS07b 共享快照祖先查找。
- [FS07b 快照继承](docs/LINEAGE.md) 通过跨存储域同号、固定提交、损坏与删除遮蔽、1024 层、32 并发、16 轮竞态和 50 万次随机对照。24 个独立示例与 29 个公开方法。55 项中 13 项部分有样本，12 项可接驱动，9 项先补共用层，21 项需特定输入。下一步验证实际父镜像与多日志时点。
- [FS07b.2 QCOW2](docs/QCOW2.md) 在存储图接入 V2、V3 的受限活动表，三层异构簇、直接及继承范围、49 类失败、同逻辑字节重映射后拒绝复用。QEMU 工具 8 种组合、三层展平和 ext4 删除前后来源边界，另测 JFFS2、50 万次随机输入及 32 轮竞态。只计存储层，不增加文件系统数。
- [FS07c 多日志时点](docs/CUT.md) 已有 1024 日志上限、50 万次独立图对照及 32 轮竞态。新格式化的 GFS2、OCFS2 镜像分别校核 6144 页和 3 份日志头，仅验证离线证据，不声明集群回放。25 个独立示例，31 个公共方法。55 项中 13 项部分有样本、14 项可接驱动、7 项先补共用层、21 项要特定输入。
- [FS07d.1 闪存页](docs/NAND.md) 主区、带外区、坏块和代次选择。三种布局各交付 JFFS2 17 件 7615 字节，标签跨 67 页，13 组非法计划、50 万次随机输入、32 轮竞态。26 个独立示例、33 个公共方法。55 项中 13 项部分有样本、15 项可接驱动、6 项先补共用层、21 项要特定输入。下一步用 UBI 实测擦除块版本。
- [FS07d.2 UBI](docs/UBI.md) 稀疏逻辑块和证据选择。两种子页各核准静态卷 255917 字节与 13 个实际动态块，跨块 4272 字节、三种顺序的 JFFS2、10 组重复和 49 组异常，2 组各 50 万次随机输入。34 个公共方法。55 项中 13 项部分有样本、16 项可接驱动、5 项先补共用层、21 项要特定输入。下一步 FS07e 处理复用压缩簇和外部正文。
- [FS07e.1 / SQ02 LZ4](docs/verification/SQ-squashfs.md) 通用解码、前置对齐和元数据缓存。独立工具 2086 块 35301484 字节，100 万次随机输入。SquashFS 版本 2 用 5 组 LZ4 和 5 组 gzip 验证小样本及两套 522 件清单。改变 1 个字面量导致 4091 字节变化，原件摘要筛选阻止误交付。下一步 EROFS 的外部块与压缩簇。
- [FS07e.2 / ER01 EROFS](docs/verification/ER-erofs.md) 设备编号和文件分块已接入。五种镜像各 286 件 287 路径 107441 字节，另测外部数据源 6 件 7 路径、26 组故障和两组各 50 万次随机测试。见全空洞文件提取差异。35 个公共入口、27 个独立示例。55 项中 14 项有部分样本、16 项可接驱动、4 项需补共用层、21 项要特定来源。下一步 ER02 压缩簇寻址。
- [FS07e.3 / ER02](docs/verification/ER-erofs.md) 两种压缩簇索引、公共位字段与条带来源。4 组各 19 件 2201107 字节，32 次索引变异、两组各 50 万次随机对照。36 个公共入口。下一步 FS07f 检查点、对象地址与层层副本，目标先处理 APFS、NILFS2 和 OpenZFS 的公共需求。
- [FS07f.1 对象映射](docs/OBJECTS.md) 验证 2 份 APFS 容器到文件树根，3 份 NILFS2 检查点到根目录。50 万次乱序与线性查找对照，32 轮竞态。37 个公开入口、28 个独立示例。55 项里 14 项部分有样本、18 项可接驱动、2 项需补共用层、21 项需特定输入。下一步 FS07f.2 分层块指针与副本。
- [FS07f.2 分层块指针](docs/POINTERS.md) 18 组 OpenZFS 旧池到池目录，184 份实际副本、54 次损坏中 51 次替换、3 次保留缺失。两组历史跨字节序。LZJB 1248 块独立对照。两个方法共 150 万次随机输入。38 个公开入口、29 个独立示例。55 项中 14 项有部分样本、19 项可接驱动、1 项需补共用层、21 项需特定输入。下一步 FS07g 卷编码和名称比较。
- [FS07g 卷名比较](docs/ORDER.md) Classic HFS 215 个字节探针、175 类、27 个复合名字，Mac Roman 对照 256 个值。修正 exFAT 的卷表重名判断，旧版限定目录 24 和 26 件，新版符合预期的 26 和 24 件，不限目录两组均 30 件。39 个公开入口、30 个仓库外示例。55 项里 14 项部分有样本、20 项可接驱动、21 项需特定输入。首轮公共方法缺口已逐项给出证据，不能推论这些文件系统已全部支持。下一步复查输入侧边界，继续 #13 旧工具对照和 #14 组合验证。
