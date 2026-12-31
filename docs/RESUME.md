# 长时间暂停后如何接手

## 先确认上下文

1. 核对仓库、当前分支、未提交工作和上游。执行 `git status -sb`、`git remote -v`、`git fetch origin` 和 `git log --oneline --decorate --all -20`。保留并行工作。默认分支用快进更新，冲突单独处理。
2. 读 [STATUS](../STATUS.md)、[路线图](ROADMAP.md)、[决策](DECISIONS.md) 和最近验证记录。检查 [未决事项](https://github.com/zorrozou/dre/issues) 与 [待合并代码](https://github.com/zorrozou/dre/pulls)。以可定位的提交、证据和验收条件判定已完成范围。
3. 与操作者核对可用远端环境、账号余量、使用限制及历史基线。不要把云资源、账号、IP、密钥、原始日志或样本上传到公共仓库。缺少历史工具只阻塞依赖它们的对照项。
4. 按直接前置选任务。更新任务编号、风险、验收样本与下一步。开发、出题、复核分离。测试结论由独立原件和逐字节结果决定。

新接文件系统时，按[方法索引](FS_METHODS.md)与[驱动指南](DRIVER_GUIDE.md)核对同类输入。修改能力声明、公开入口或样本时，应在远端运行公开符号检查与注册表对照。`go test ./internal/driver` 核对方法声明和文档链接，`DRE_REMOTE_LAB=1 python3 test/capabilities.py "$DRE"` 比较构建产物、格式清单、输入判断和测试入口。

新增或修改文件系统时，按 [FS05 六项标准](FS_ACCEPTANCE.md)复测全部登记驱动。先查[分项记录](verification/FS05.md)。核对程序输出的 `QA06 all`、`FS05 all` 汇总、各格式实际跑过的脚本和未覆盖范围。不要把跳过私有挂载的基础检查登记为通过。

有新驱动时，按[一致性检查](DRIVER_CHECKS.md)增加独立原件与负例，包括 `test/driverfixtures.py` 的卷样本。默认回归不做私有挂载，完整环境另外设置 `DRE_PRIVATE_MOUNT=1`。

继续 [#13](https://github.com/zorrozou/dre/issues/13) 的文件雕刻时，按[内部长度复测](verification/M3-lengths.md)保留六组旧配置的正确并集。先核对普通验证，再在同一远端准备 Pillow、genisoimage 和 isoinfo，显式启用 `DRE_MEDIA=1`。继续[图片规则](verification/M3-images.md)时，除了精确件数也要看旧输出仅含前缀的情况。复测 [ZIP](verification/M3-zip.md) 时，`DRE_ARCHIVE=1` 启用大目录，`DRE_JARS` 指定公开样本。检查同长度输出有无零填充。[PDF](verification/M3-pdf.md) 的扩展样本需 `DRE_PDF=1`，核对两个已知告警、少换行件与正文截短件。[ELF](verification/M3-elf.md) 的编译样本用 `DRE_EXE=1`，只核对原件，禁止执行恢复结果。[PE](verification/M3-pe.md) 对照用同一开关，加上 GNU objcopy、objdump 和 file。[Mach-O](verification/M3-macho.md) 额外设置 `DRE_LLVM=1`，需 llvm-lipo 和 llvm-readobj。[混合输入与八组复测](verification/M3-boundaries.md) 汇总独立计分和位置证据，按原件逐件判断。每组旧工具与 DRE 的组合必须使用同一镜像，按独立原件判分。复测 [Lucene](verification/M3-lucene.md) 时准备对应的 Java 21 和 `DRE_LUCENE`，分开记录协议、123 项后缀和两轮真实索引。另在存储回归中核对[批量校验与尾标](CRC.md)，先查预算、完成状态，再按原件和来源位置判断。[逻辑文件校验](STREAMS.md)测试同时在文件系统脚本中设置 `DRE_MIXED=1`，核对压缩视图与原件的 15 类规则、两处进程中断和索引切换。

继续 [#14](https://github.com/zorrozou/dre/issues/14) 时先看[精简映射与断点](verification/M4-restart.md)。同一逻辑卷使用新来源、新映射或另一个时间点时保留旧作业，重建计划。每次中断后同时检查状态文件、临时物和正式交付，避免只对比退出码。S29 的[补盘与交付比较](COMPARE.md)在两次完成后执行，从新增逻辑区间而非回执数量核算变化。

## 执行环境

- 只在授权的远端隔离目录构建和测试。不要在开发者机器运行项目、测试、性能或造盘命令。
- 首轮使用普通文件及合成数据，不依赖裸设备、挂载、格式化和管理员权限。新目录按运行批次隔离。保留输入摘要、程序版本、命令、输出和失败信息。
- [文件系统实验](verification/M2-ext4.md) 的内核删除样本额外使用私有挂载命名空间，仅处理脚本刚创建的普通文件。不得传入真实设备。未启用该实验时记录跳过。
- 设备专项另行核对稳定标识、授权、独占锁和工作盘。不可默认使用任何固定盘符。严格分离源、造样、报告和交付。
- 文件系统实验所需的 `hfsprogs`、`f2fs-tools`、支持 gzip、LZ4、LZO、XZ 和 Zstandard 的 `squashfs-tools`（[驱动版本 5](verification/SQ-xz.md)需重建索引与计划）、`dosfstools`、`exfatprogs` 等工具只用于指定实验环境。核对[各格式实测记录](../STATUS.md)的版本与边界。
- 发布包要求纯 Go。竞态检测可以在远端使用专门的开发工具链，不能把开发依赖引入发行包。

## 每次交接

每个可复核变更使用任务编号，先在远端验证同一份源代码，再推送。更新 STATUS、验证报告与下一条可运行的命令。区分已验证、部分完成、未运行、被阻塞和已知问题。代码合并或模型配额中断前经常提交小步进度，避免把聊天历史作为唯一记录。

## 首版不可退步的边界

无源写入、无越权交付、无静默漏报缺口、无错误版本冒领、无已验证能力丢失。恢复率以已知原件为分母，保留未尝试、重复与误报，商业软件的候选数量不能替代正确性。

## NTFS 任务重开

涉及 NTFS 的旧作业须按版本 8 重建计划和索引，保留旧交付供核对。先复核授权范围和来源，再分别核对文件内容、路径、版本和原件摘要。只有主引导缺失且知道准确卷尾时才考虑备用引导。见[专项记录和复测步骤](verification/M3-ntboot.md)。未验证 Windows 原生磁盘。

## 存储层验证补充

- `DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 需要 dosfstools、exfatprogs、内核 vfat 与 exfat、[分配对照](ALLOCATION.md)所用的 dumpe2fs、xfs_db、ntfscat、ntfscluster、pvck、mdadm、thin_restore、thin_check、thin_dump、带 LZO、Zstd 和 XXH64 的 btrfs-progs、测试用 liblzo2.so.2、libxxhash.so.0、libzstd.so.1 和各文件系统造样工具。[Btrfs 多副本、LZO、XXH64 和 Zstandard](verification/BT-btrfs.md) 为 `btrfs/12`，增加混合块组中的树页判断，须重建计划和索引。启用私有挂载时还会生成临时 Btrfs 一至四成员与 [OverlayFS 目录改名样本](OVERLAY.md)。`overlay/5` 须重建旧计划与索引，含 OCI。用 `DRE_BEFORE_USERXATTR` 指向 #128 构建的旧程序可复查 5 字节误交付与版本拒绝。只用普通文件，不激活卷或阵列。内核删除实验的启用条件见上文。
- 由 `recovery/4` 切换至 `recovery/5` 后，应重新生成计划和作业。之前的报告保留供查阅。复核[精简池与文件历史](verification/M4-lvm.md)时，分别核对当前卷可读字节、历史可交付字节、快照版本和逐段缺口。
- [UDF](verification/UD-udf.md) 的混合光盘需要 `genisoimage`。使用 `DRE_UDF=1` 和 `DRE_PRIVATE_MOUNT=1` 时，另备 `udfinfo`、`isoinfo`、`mkudffs` 和内核 UDF。可在测试机普通用户目录解包 udftools，向私有造样脚本提供与本机 APT 候选摘要一致的 `DRE_UDF_DEB`，无需安装服务。
- [CramFS](verification/CR-cramfs.md) 需要测试机上的 `mkfs.cramfs` 和 `fsck.cramfs`，覆盖 FSID v2 和 512 至 65536 字节页。内核挂载不参与 CramFS 造样。新增驱动也要更新 `test/driverfixtures.py`，检查所有已注册驱动的重放结果。
- [压缩单元](UNITS.md)需分别核对输入分片、展开字节和文件切片。引擎反例用 `go test -count=1 -run TestDecodeAndResume ./internal/engine`，真实镜像与变更后的驱动版本另记。

## 扩展驱动的接手检查

每次先查 `dre capabilities --details`，对照[文件系统评审与当前声明](FILESYSTEMS.md)。它不读盘也不证明特定镜像可恢复。选择 [#31](https://github.com/zorrozou/dre/issues/31) 的下一个未决反例，补驱动、共用层或特定输入。新驱动按[指南](DRIVER_GUIDE.md)同步版本、独立样本与适用范围。远端 `DRE_REMOTE_LAB=1 scripts/verify.sh` 会从实际 CLI 复核清单。最后更新当前进度与对应 GitHub 任务。

对历史区间先查[截断与覆盖](RANGES.md)，未知页大小先看[多种对齐方式](PAGES.md)。[首次打开](PREPARED.md)的对照需要同一批镜像、优化前后的二进制和退出测试程序。ext4 驱动升级至 `ext4/13`，旧计划与索引重新生成。[旧式组校验](verification/ET-gdt.md) 的测试依赖 e2fsprogs 与 libext2fs.so.2。[多备份恢复](verification/M3-ext-backup.md)由 `test/extbackup.py` 验证，重建前核实日志和分配信息。XFS 驱动升级至 `xfs/7`，旧 XFS 计划和索引重新生成。显式 [backup](verification/M3-xfs-backup.md) 需 `DRE_PRIVATE_MOUNT=1` 执行三种几何、五处中断和冲突反例。跨位置卷头先核对[布局和证据数量](GEOMETRY.md)，远端 `test/geometry.py` 验证 10 个真实镜像。#31 保留框架扩展清单。ET07 复测先看[旧布局的外部树](PRIOR_TREE.md)。在远端运行 `scripts/verify-filesystems.sh`，确认包含 `test/rawtree.py` 的原件与续跑结果，另用获准的旧程序做对照。失去索引页看[无父叶和区间组合](CHAINS.md)，核对缺失与推测能否区分。[显式零假设](HYPOTHESES.md)另测摘要、断点、交付、比较以及不一致的检查点，[候选块长](BLOCK_PROBE.md)另测多解、未完成与旧参数约束。旧布局算法升级到版本 2，版本 1 的历史作业需另建计划。每个新增公共入口同步 `FS_METHODS.md`、仓库外示例及远端检查。增加驱动时再登记专有造样、部分恢复边界和身份冲突行为。

虚拟盘恢复先核对[父镜像授权和表摘要](QCOW2.md)。常规存储回归包含独立造样。临时测试目录可提供 `qemu-img`、`qemu-io` 及 `DRE_QEMU=1` 复现转换对照。额外设置 `DRE_FLASH=1` 并提供支持 LZO 的 `mkfs.jffs2` 和 `jffs2dump` 可复核闪存主区大小端镜像。[JFFS2 驱动版本 2](verification/FS-jffs2.md)需重建旧计划和索引。

## 文件系统扩展评审的验收入口

[来源与调用方向](SOURCES.md)和[逐项方法](FS_METHODS.md)应与 [README](../README.md) 一起维护。远端 `test/capabilities.py` 以 Markdown 表、程序实际声明和被脚本调用的示例为依据，核对总数、入口和证据文件。新增条件从未命中时要注明本轮跳过，不能算作实测。

| 可选实验 | 远端条件和复现入口 |
| --- | --- |
| `DRE_JOURNALS=1` | [GFS2 与 OCFS2](CUT.md) 用户态造样和只读核验 |
| `DRE_FLASH=1` | [JFFS2](verification/FS-jffs2.md)、[NAND](NAND.md)、[UBI](UBI.md)、[EROFS 多块簇](verification/ER-erofs.md)（`erofs/4` 需重建计划和索引）与 LZ4、[LZO1X、Zstandard、DEFLATE](UNITS.md) 和 XXH64 对照，独立工具需 liblz4.so.1、liblzo2.so.2、libzstd.so.1 和 libxxhash.so.0 |
| `DRE_COW=1` | [APFS 和 NILFS2](OBJECTS.md) 两种映射方案的初始检查点 |
| `DRE_ZPOOL=1` | [OpenZFS 升级样本](POINTERS.md)，需配置测试样本、头文件与参考工具目录 |
| `DRE_CLASSIC=1` | [Classic HFS](ORDER.md) 比较与编码参考，hfsutils 的 HOME 隔离 |
| `DRE_HADOOP=1` | [HDFS 校验单元](INVENTORY.md)，Java 21 和测试类路径 `DRE_HADOOP_CP` |

以上可选项只依赖远端的测试工具。`DRE_MEDIA=1` 和 `DRE_QEMU=1` 的用途见上文。默认构建不依赖这些外部包。更新 exFAT 驱动时，`exfat/2` 的索引不能视作 `exfat/3` 的结果，须重新跑卷上大小写表两组反例。

目录清单类驱动接手先看 [ObjectList 与跨版本验证](OBJECT_LIST.md)。在指定服务器提供同一旧提交的 `DRE_BEFORE_LIST` 和 `DRE_BEFORE_LIST_WORKER` 两个可执行文件，再开 `DRE_FLASH=1` 复查六组双向中断、封存和选取。若改变对象次序或批次边界，应重新评估驱动版本。

[Linux ROMFS](verification/RO-romfs.md) 的基础测试与驱动验收自动生成小镜像。额外设置 `DRE_ROMFS=1 DRE_PRIVATE_MOUNT=1` 并提供系统 genromfs 或匹配 APT 元数据的 `DRE_ROMFS_DEB`，可复核 5 种对齐、内核读取与恢复进程退出。识别依据是 `-rom1fs-` 和校验后的逻辑区间。核对位置时确认 `Probe.BlockSize` 大于零。

[找卷验收](LOCATOR.md)在远端 `test/driverfixtures.py` 中记录 FS04e。每个新增可定位驱动都要提供独立长度、偏移错误和第二次探测样本。`test/partitions.py` 验证混合无分区表镜像，不得额外写出文件。

对照 [ET09 系统区与文件映射](verification/ET09-system.md)复核 `ext4/16`（含 ext2、ext3）和 `overlay/5`。先保留旧输入和作业，按新驱动重建计划与索引。用 `DRE_BEFORE_EXT_SYSTEMS` 指向 `9d3e62e` 的 CLI，执行 `test/extstructure.py` 或完整文件系统回归。核对七卷、五次日志记录读取缺口、十组驱动升级对照。普通文件的物理数据块按 `debugfs bmap` 逐逻辑块确认。`debugfs blocks` 还会列出间接页，不能将该页当作正文。

Btrfs 驱动为 `btrfs/12`。含旧版 Btrfs 驱动的计划和索引请保留归档，从原输入重新建计划、授权和生成索引。复验时把 `DRE_BEFORE_BTRFS_LOCATOR` 指向 `6f85010` 的版本 10 旧程序，`DRE_BEFORE_BTRFS_RESERVATIONS` 指向 `9d3e62e` 的版本 11 旧程序。均使用实验环境内的绝对路径。详见 [BT08a 和 BT09](verification/BT-btrfs.md)。未设置时只跳过各自的双向对照。

继续 FC04 时先看[连续压缩流](verification/M3-packed.md)。`test/compressed.py` 的默认测试只依赖 Python 标准库，另传获准的旧程序即可在同一镜像上执行六种配置。用 `test/streams.py` 核实逻辑流与交付范围，切勿把压缩流内的独立证据混作新增交付。

Zstandard 独立帧与文件系统单元共用解码实现。额外设置 `DRE_FRAME_LIBS=1` 以参考库生成边界样本，另跑 `python3 test/zstd.py`，并复查 Btrfs、SquashFS 和 EROFS 的单元读法。详见 [FC04b](verification/M3-packed.md)。

[FC04c](verification/M3-packed.md) 的 LZ4 帧同样可用 `DRE_FRAME_LIBS=1`，需实验机的 liblz4 和 libxxhash。文件系统单元对照另跑 `python3 test/lz4.py`、SquashFS 和 EROFS。

[FC04d 归档](verification/M3-records.md) 复核 `test/tararchives.py`、`test/oci.py`、`test/overlay.py`。`DRE_ARCHIVE=1` 加入 GNU tar 样本，`DRE_RESTART_TEST` 指向同一源码编译的 pkg/dre 测试程序。多成员归档必须从验证中途退出，确认后续成员没有重复交付。勿使用提取到宿主路径的方式核验。

[FC04e cpio](verification/M3-records.md) 另跑 `test/cpioarchives.py`，`DRE_ARCHIVE=1` 使用 GNU cpio、bsdtar。核对 `test/binary.py` 输出中对齐默认配置的 `extra zeros` 和 `prefix`，完整字节一致、尾零多和前段残缺分开统计。

[FC04f ar](verification/M3-records.md) 使用 `test/ararchives.py`。`DRE_ARCHIVE=1` 准备 GNU ar、gcc、bsdtar、dpkg-deb。只构建与列出合成数据，不安装包或执行恢复出的程序。单独设置 `DRE_RESTART_TEST` 复测 74 份内嵌归档的边界。

[FC04g lzop](verification/M3-packed.md) 的独立程序测试使用 `DRE_LZOP=1`，需 lzop 和 liblzo2。另跑 `python3 test/lzo1x.py`、SquashFS、Btrfs LZO 与 `test/streams.py`。归档实物可增设 `DRE_ARCHIVE=1`。对照库与程序仅供造样，不随 DRE 分发。

[ET06b.1 主组描述符表重建](verification/M3-ext-backup.md) 使用 `test/exttables.py` 和 `DRE_PRIVATE_MOUNT=1`。需要与当前代码配套的 `DRE_RESTART_TEST`。选择 `DRE_BEFORE_GDT_RECOVERY` 指向 `be68bf8` 的 CLI，双向复测计划和索引。后续重格式化场景须独立区分旧 UUID、旧日志与新卷分配证据，不要解除 `backup-gdt` 的同卷限制。

[ET06b.2 旧卷盘点](BACKUPS.md) 使用 `test/backups.py`。先检查 `backup_survey.complete` 和 `backup_layouts`。单份不授权，不能按副本票数在多个 UUID 中选取旧卷。用可选探测适配器对照 5 个重格式化样本，已确认副本数量会随新卷布局与写入变化。继续旧日志时独立核对目标身份、分配和释放历史。

[ET06b.3 旧日志内联恢复](verification/M3-prior-journal.md) 用 `test/formerlog.py` 和 `DRE_PRIVATE_MOUNT=1`，传同版本 `DRE_RESTART_TEST`。同图对照 64 组加 9 张内核镜像。严格与显式卸载分开统计。先从 `formerVolume.open` 和 `formerFiles.stableRelease` 检查旧日志、释放和现卷占用，再实现以 inode、代次、长度、原始摘要为条件的定向恢复。现有 `--match-sha256` 只负责收窄，不能单独扩大授权。

[ET06b.4 指定 extent 正文](verification/M3-extent-digest.md) 用 `test/extentdigest.py`、`test/extjournal.py`、`test/formerlog.py`，同样传入隔离挂载和重启程序。44 项同图与旧实现一致。另 15 张跨格式镜像有 7 张仍缺交付。先分别检查新 XFS 的空日志、ext4 无留存或无日志、延迟初始化和大簇的现卷分配证据。不能把无法读取和没有记录合并。下游以明确指定的整件摘要同时核实身份与内容。

[ET06b.5 初始分配](verification/M3-initial.md) 已补足前述 7 张漏恢复。31 组相符。用 `test/initial.py`，可选 `DRE_BEFORE_INITIAL` 指向 `5f45dae` 版本。下一步检查早期内核的旧卷定向选择、重格式化前的孤儿证明和独立旧卷身份。新卷初始状态检查必须保留历史未知，禁止推广至无独立摘要的恢复。

[ET06b.6 原位旧孤儿](verification/M3-prior-orphan.md) 用 `test/oldorphans.py`，与上项同样传入 `DRE_PRIVATE_MOUNT=1` 和 `DRE_RESTART_TEST`。`orphanWalk` 只负责旧名单、inode、索引和完整分配声明。`formerVolume.checkOrphanData` 独立切分新卷冲突。先用单个已封口 JBD2 事务核对旧 GDT、名单、inode 以及撤销和新代次反例，再开放新 ext4、XFS 的组合。对错误、未知和实际覆盖分别评分，禁止发布隐含补零的整件。

[ET06b.7 旧名单日志](verification/M3-orphan-log.md) 在同一环境运行 `test/orphanlog.py`。先从 `committedOrphans` 看同一笔事务内的名单、组表、索引和独立摘要限定。新卷占用和历史不确定仍分别记入 `missing` 和片段限制。

[ET06b.8 末笔缺提交块](verification/M3-orphan-home.md) 用 `test/orphanhome.py` 验证。8 次同图均已核对。先查 `jbd2.CheckUncommitted` 与 `homeOrphans`。未提交的事务只用于发现冲突，不能充当原件或覆盖原位元数据。

[ET05a.2 外部终态](verification/M3-extjournal.md) 与 [ET03d 旧链式名单](verification/M3-orphan.md) 运行 `test/extjournal.py`、`test/exttables.py`、`test/orphans.py`。先查 `terminalSlot`。`DRE_BEFORE_TERMINAL` 和 `DRE_BEFORE_GDT_RECOVERY` 指向旧版 CLI，交接时按 ext4/14 重建计划及索引。下一步处理需要恢复标志的内置脏日志，必须显式选择、只读叠加，普通扫描继续拒绝待回放卷。

[ET05b.1 回放视图](REPLAY.md) 先看 `examples/replay`。[ET05b.2 内部 JBD2](verification/M3-active.md) 查 `jbd2.ActiveLog`、`replayState.build` 和 `check`，运行 `test/active.py` 与 `test/active_names.py`。保留原始物理来源，默认禁止自动回放。[ET05b.3 快速提交区](verification/M3-fast-commit.md) 从 `jbd2.FastLog` 取得普通提交及快速提交窗口，再调 `fast.Read`。不可根据快速提交头推断当前序号。ET05b.4 用 `test/fastcommit.py` 核对 `--method fast-commit` 在同轮内新建、改名、复用和释放。ET05b.5 查 `fast_earlier.go`、`fast_ranges.go` 和 `test/fastprior.py`。可设 `DRE_BEFORE_FAST_HISTORY` 指向 ext4 14 复验计划和索引互拒。后续检查多目录、多叶和保留的未写入区间。

[XF06c.2a 整组 0 丢失](verification/M3-xfs-backup.md) 从 `internal/fs/xfs/backup_probe.go`、`prepared.go`、`reservations.go` 与 `test/xfsgroups.py` 续作。旧 CLI 取 #156 的 XFS 7，设 `DRE_BEFORE_LOST_GROUP` 可在隔离环境复验升级。使用 `--probe-backups` 不产生文件。`surviving-groups` 仅显式选择。跟进 V4 无 CRC 的独立约束和目录证据。

[XF06c.2b 只有卷前段](TRUNCATED.md) 查 `examples/truncated` 和 `pkg/fsdriver/truncated.go`。必须在驱动内确认原卷长度。临时视图仅用于查元数据，所有正文地址须投回原始成员。现有卷头盘点仍要求卷长不超过实际授权范围。

[XF06c.2c XFS 卷尾缺失](verification/M3-xfs-truncated.md) 查 `internal/fs/xfs/truncated.go` 与 `test/xfstruncated.py`。XFS 9 重新生成计划与索引。测试机开启 `DRE_PRIVATE_MOUNT=1`，指定 `DRE_RESTART_TEST` 和 #158 CLI 的 `DRE_BEFORE_TRUNCATED`。分别核对足长、截断、内部坏区、日志与 inode 的截点。保留 #159 CLI 用于下一轮版本隔离。

[XF06c.2d V4 与 V5 非稀疏卷](verification/M3-xfs-v4.md) 先读 `internal/fs/xfs/v4.go`、`v4_inode.go` 和 `test/xfsv4.py`。XFS 10 重新建立计划与索引。指定机需 `DRE_XFS_V4=1 DRE_PRIVATE_MOUNT=1`，`DRE_BEFORE_V4` 取 #159 的 CLI，`DRE_RESTART_TEST` 取同代码树的作业测试程序。V4 的日志确认、短目录和常规文件范围不能扩展为已验证的所有旧卷。接着检查块目录、多级分配树与历史卷。

[FC04h 7z 和 RAR](verification/M3-containers.md) 运行 `test/containers.py` 和 `test/streams.py`。设置 `DRE_ARCHIVE=1` 开启外部读回，外部写入 7z 时用可定位的文件。

[FC04i Java 类文件](verification/M3-class.md) 运行 `test/javaclasses.py`，可用 `DRE_CLASS_JARS` 指定材料。注意独立目录长度核对与磁盘交付数量分开统计。

[FC04j TIFF 和 BigTIFF](verification/M3-tiff.md) 运行 `test/tiffimages.py`，指定 `DRE_TIFF=1` 对合成布局使用独立解码器。逻辑流对照见 `test/streams.py`。

[CP03a 三仓同图重跑](verification/CP03-replay.md) 按 `test/replay.py` 对两个锁定批次独立检查，另用 `test/baseline.py --sparse` 复造。BA02 的汇总与 CP03 的逐项记录分开。新增模式先补独立原件与受损反例。

[FC08 原始分片和反查](verification/FC08-raw.md) 按文档核对 `.bin`、`.idx`、`.map` 和可选 `.part`，结合 `pkg/rawindex` 独立反查。变更引擎公共发布路径后重跑 FS05 与 QA06。

[CP03b 功能组与规则逐项对照](verification/CP03-matrix.md) 先核对 CP03-rows.md，再用两份冻结程序和独立字典复跑。追加样本时按编号复查差异，不借用其他入口的成绩。

[FC04k Ogg 页与交错流](verification/M3-ogg.md) 按 F025 重跑 10 件，区分完整组与独立前缀，更新逐项表时保留原有批次。

[FC04l FLV 标签与脚本数据](verification/M3-flv.md) 复核 F024 的结构分级、标签前缀和缺口。独立工具的容器识别与轨道判断分开记录。

[ET08d ext4 目录页与已删除名字核对](verification/ET08-directories.md) 从 `test/directory.py`、`examples/directory` 和 `internal/fs/ext4/inspect_directories.go` 续作。对照删除前后的父目录页、代次和事务，不得用猜测的旧名扩大交付范围。

[ET08e 日志核对已删除目录名](verification/ET08-history.md) `test/directoryhistory.py` 以两次相邻提交、位图、父子 inode 和根页相互印证。继续验证不同提交的改名及多页父目录，不能按当前编号直接补名。

[FC04m XZ 与 LZMA 压缩件](verification/M3-xz.md) 先用服务器的 `test/lzstreams.py` 和 `test/lzcodec.py`，可选 liblzma 无标志造样器。XZ 内容校验与压缩件摘要分别检查，另见 [SquashFS 的 XZ 块](verification/SQ-xz.md)。分支转换过滤器尚待验证。

[SQ05 SquashFS XZ](verification/SQ-xz.md) 重建原有计划和索引。指定服务器运行 `test/squashfs.py`，保留独立解包、旧版不支持对照与双成员缺口检查。

[FC04n Matroska 和 WebM](verification/M3-mkv.md) 测试机使用 `test/matroska.py`，可设 `DRE_MKVTOOLS=1` 调用 mkvmerge、mkvinfo、mkvextract 和 opusenc。未知长度或中断的 Segment 限前缀，未检验播放质量。

[FC04o MP4 与分段媒体](verification/M3-mp4.md) 指定实验机用 `test/mp4boxes.py`。需要检查 FFmpeg 原件时另设 `DRE_FFMPEG` 和 `DRE_FFPROBE`。注意零长度媒体箱只能参考已验证数据的位置。

[FC04p MP3 连续帧](verification/M3-mp3.md) 指定实验机执行 `test/mp3frames.py`，可选 LAME 和 FFprobe 对照。长文件注意独立帧头数和标记额度。两段无标签且参数相同的裸流可能只能确认一段连续区间。

[CP03c 重叠签名和完整校验尾](verification/CP03-overlap.md) 在实验服务器按文档运行 Java 封装对照和逐项重放。另 5 个 Lucene 标签及 gzip 宽头仍需独立证据。

[FC04q MySQL 二进制日志](verification/M3-binlog.md) 在实验机运行 `test/binlog.py`。可选 `DRE_MYSQL_BASE` 生成独立样本，`DRE_BINLOG_STRESS=1` 验证事件数限制。没有做事务回放。

[FC07a 空闲雕刻交付](verification/FC07-free.md) 在指定服务器运行 `test/freecarves.py` 和文件系统回归。核对 `carve_space` 状态与 blocker，继续以 XFS 专用入口对照 21 个 X 编号。

[FC07b XFS 双入口逐项对照](verification/FC07-xfs.md) 运行 test/xfscases.py 和 ruleledger.py 对照两种旧入口，继续 X017、X019～X021、残留 inode 及共享区间。

[FC07c RPM v4 和 v6](verification/FC07-rpm.md) 在隔离环境运行 test/rpmpackages.py、独立 RPM 6.0.1 组和两种 XFS 入口。余 X019、X020、X021 需按数据库页、记录和原始范围分别核对。

[FC07d PostgreSQL 堆页](verification/FC07-pgheap.md) 在隔离环境运行 test/pgpages.py、独立 PostgreSQL 18 组及旧入口矩阵。继续 X019、X020，分开说明页面、记录和整文件依据。

[FC07e PostgreSQL 预写日志段](verification/FC07-pgwal.md) 在隔离环境运行 test/pgwal.py、独立 PostgreSQL 18 组及旧入口矩阵。继续 X019，分别核对表空间大小、各页完整性与文件结尾。

[FC07f InnoDB 独立表空间](verification/FC07-innodb.md) 在隔离环境运行 test/innodb.py、独立 MySQL 8.4 组和两种 XFS 入口。继续 FC10 的跨源范围、起点和文件结尾对照，以及 FC06 业务格式和文本规则。

[FC10a 混合内容跨来源复核](verification/FC10-mixed.md) 运行 test/crosssources.py，或开启 DRE_MIXED=1。复核前次的 21 项 XFS 对照，保留尚未完成的版本、碎片和冲突比较。

[FC06a 文本块识别与旧入口实测](verification/FC06-text.md) 在指定实验环境运行 test/textreference.py 及 internal/validate/plain，继续接入按块扫描、合并、续跑与实际导出。

[FC06b 文本片段扫描与交付](verification/FC06-blocks.md) 在隔离环境用 DRE_TEXT_FULL=1 和 DRE_RESTART_TEST 运行 test/textcarves.py，再核对测试账本的标签与字节维度。

[FC06c、CP03d 逐项核对文本与五个 Lucene 旧标签](verification/CP03-variants.md) 在隔离实验环境运行 test/ruleledger.py 及 test/ruleoverlap.py，继续 FC06 的事务日志与弱标记，避免把分块线索当作完整文件。

[FC06d Elasticsearch v3 连续操作](verification/FC06-translog.md) 在隔离环境用固定测试库运行 scripts/verify-translog.sh，再用相同版本的中断工作进程运行 test/translogs.py。实际恢复优先选择带完整校验的入口。

[FC06e F063 旧分块线索](verification/FC06-hint.md) 在隔离环境中用 test/transloghint.py 和 test/ruleledger.py 核对旧分块线索。继续 FC05 可配置规则和 FC09 扫描控制，保留五项未证实编号。

[FC09a 只读统计、分页与工具返回量](verification/FC09-query.md) 仅在实验机用同版测试进程运行 test/queryreports.py 与 test/fsquality.py。可另用缓存的编码表复核五类样本。继续 FC09 的仅报告模式与扫描控制。

[FC09b 只验证并估算交付](verification/FC09-preview.md) 在隔离环境用 test/preview.py 验证仅报告的独立计划和中断恢复。后续核对 FC05 可配置格式与 FC09 参数、限制和并发分片。

[FC05a 可移植的自定义记录规则](verification/FC05-rules.md) 指定环境执行 test/customrules.py 以及 pkg/filecheck 的 FuzzRuleScan，保留原有 246 项分母。继续核验 FC09 的扫描边界及大小、时间和并发控制。

[FC09c 选择起始块与长度范围](verification/FC09-selection.md) 使用 test/scanselect.py 对照原始冻结程序，单独区分查找起点和读取授权。继续核对扫描时间、分值、格式窗口及分片并发。

[FC09d 限时扫描和续跑](verification/FC09-time.md) test/scantime.py 可选真实计时。检查时间、读量和候选限制的区分，后续补多线程结果比对和格式范围。

[FC09e 单次读取内并发查找签名](verification/FC09-parallel.md) test/parallelscan.py 核对输出与恢复进度，test/scanspeed.py 仅在隔离内存盘计时。继续按格式验证分值和扫描窗口。

[FC09f 分别筛选证据等级和规则参考分](verification/FC09-thresholds.md) 用 test/thresholds.py 实测等于门槛与门槛提高 1 分的输出，继续核对按格式限界和其余变体。

[FC09g 单件输出前缀和缺口核对](verification/FC09-prefix.md) test/outputprefix.py 区分输出前缀和读取限制。继续分开核对向前解析记录和按标记查找尾部的窗口。

[XF06d 实时区分阶段释放](verification/XF06-rt-retirement.md) XFS 驱动升至 11，旧计划与索引需重新生成。test/xfsretirements.py 用真实卷和固定时序核对映射。单一大批写入的多记录事务仍需单验。

[XF06e 核对 XFS 跨记录提交](verification/XF06-spanning.md) XFS 驱动更新至 12，旧计划及索引重新生成。test/xfslogspan.py 检查三条物理记录、7 个反例及中断。继续核对已释放整组的历史记录。

[FC09h 每个候选的校验距离](verification/FC09-window.md) test/validationwindows.py 核对两类校验窗口与相邻记录。继续核对原始分片和多项扫描参数的组合。

[CP01b 附加裁零副本](verification/CP01-trim.md) test/trimcopies.py 核对普通、深度及组合，额外副本、写入预算及五个中断点。继续核对同一映射、同一叶与历史版本的去重差异。

[CP01c 复查 ext4 重复映射](verification/CP01-repeated.md) test/repeatedleaves.py 含日志与残页同位置、已知文件尾、索引、分片筛选和中断。继续复核已分配区域能否作为额外的元数据来源。

[CP01d 核实 ext4 已分配索引页](verification/CP01-allocated.md) test/allocatedleaves.py 已覆盖已分配页交叉核实与目标块隔离。继续验证异常续跑与 XFS 各入口。

[CP02c 按阶段选择 XFS 记录](verification/CP02-methods.md) test/xfsphases.py 核对日志阶段、现存授权、索引、缺口、读写预算及恢复。继续对齐复制上限与并发交付。

[XF06f XFS 整组释放后提取历史片段](verification/XF06-released.md) test/xfsreleased.py 核对整组释放场景、12 组冲突、索引和 5 个中断点。限完整第一轮内置日志和已核对的经典实时区。普通数据区对照待做。

[CP02d 按剩余额度交付最后一段](verification/CP02-copy-limit.md) test/copylimit.py 用未限额导出为参照，核对最后一段、缺口、索引、预估、状态与重开。旧工具的稀疏计数和并发导出需另验。

[CP02e 多文件并行准备与有序发布](verification/CP02-workers.md) test/exportworkers.py 和 test/fsquality.py 对照串行、并发、限额、摘要与片段、中断和预留身份。真实磁盘吞吐和旧工具并发仍待比。

[RU03a 按逻辑范围预览正文](verification/RU03-samples.md) test/samples.py、test/fsquality.py、cmd/dre/preview_test.go。复用批准计划和最新查询版本。整批共用输入复核，计量与交付分开。后续补输出复核和诊断。

[RU03b 离线复核已交付内容](verification/RU03-verify.md) test/receiptcheck.py、test/fsquality.py 和 cmd/dre/verify_test.go。用原批准计划和当前检查点重读输出，原镜像可离线。按 all_verified 和异常分类判断结果。

[RU03c 复盘已保存的任务](verification/RU03-diagnose.md) test/diagnose.py、test/fsquality.py、test/diagnosetokens.py。先取诊断和当前版本，按 next 查看证据、核对预算或复核交付。旧记录没有原因时保留未知。

[RU03d 可执行文件内置自检](verification/RU03-selftest.md) test/selftest.py、internal/selfcheck 和 cmd/dre/selftest_test.go。用目标主机上的 dre selftest 检查内置能力。成功不能替代独立原件验收。

[RU03e 工作目录合成试跑](verification/RU03-workspace.md) test/workspacetest.py 和 internal/selfcheck/scratch_test.go。仅对可信交付目录做合成试跑，保持失败处的外来文件。

[PF01a 批量导出复用检查点](verification/PF01-publication.md) test/checkpointpages.py、test/checkpointbench.py。复核完整目录以及版本边界。后续检查验证阶段的大清单、16 MiB 限制和小件读取放大。

[PF01b 雕刻校验复用候选页](verification/PF01-validation.md) test/validationpages.py 和 test/checkpointbench.py --estimate。超过默认检查点容量时检查 checkpoint_size 及未校验头数。

[PF01c 显式大任务断点预算](verification/PF01-capacity.md) test/checkpointcapacity.py 和 internal/job/expanded_test.go。遇到 checkpoint_size 先核对已保存位置，改变额度要使用新计划。

[PF01d 减少密集 GZIP 小件预读](verification/PF01-read.md) test/readprobe.py、test/readbench.py，其他格式及映射视图仍用固定窗口。重复测量应匹配任务和数据分布。

[PF01e 存储容量中断与安全续跑](verification/PF01-storage.md) test/storagestop.py 和 internal/engine/storage_failure_test.go。保留当次停止码，stop_save_failed 表示记录未确认，应另行核实已保存的现场。

[SN01a 跨任务路径版本查询](verification/SN01-versions.md) test/versions.py、test/fsquality.py、cmd/dre/versions_test.go。下一步补 LVM2 传统和精简快照的来源核对。

[SN02a LVM2 快照版本来源](verification/SN02-lvm.md) test/versionlvm.py、internal/layout/lvm2/record_test.go、internal/engine/lvm_saved_test.go。继续核对 XFS、NTFS 及多流和授权目录的历史视图。

[SN01b 多视图的流名与状态筛选](verification/SN01-streams.md) test/versionmatrix.py、pkg/dre/version_filters_test.go。继续核对没有确认路径的对象与父目录失效、分配变化。

[SN02b 按对象号查找失名版本](verification/SN02-objects.md) test/versionobjects.py、pkg/dre/version_objects_test.go。接续验证 NTFS 同名重建、父目录与簇复用。

[NT03a 同名文件重建、记录复用与再释放](verification/NT03-history.md) test/nthistory.py、test/fsquality.py。继续检查两个已删除对象指向同一段可读内容的风险。

[NT03b 已删除 NTFS 记录映射重叠提示](verification/NT03-overlap.md) pkg/dre/ntfs_overlap.go、test/nthistory.py。继续核对属性列表、命名流、稀疏区和压缩单元的联合缺口。

[NT04b NTFS 多流、属性列表与压缩联合验收](verification/NT04-mixed.md) test/ntmixed.py、test/ntlist.py。下一步用错位、备用引导与缺盘阵列逐流复查。

[NT05c 错位 NTFS 的 RAID6 逐流对照](verification/NT05-array.md) test/ntarray.py、test/mdten.py。继续解决已知相邻区间由于底层条带边界生成过多片段的问题。

[CP02f 按连续逻辑区间交付片段](verification/CP02-join.md) test/joined.py、test/ntarray.py，internal/catalog/fragment_intervals.go。下一步核对 Linux 只读块设备的身份、占用与输出隔离。

[OS01a Linux 块设备身份](verification/OS01-linux.md) internal/platform/linux、internal/source、test/readonly.sh。下一步做独占只读打开、句柄复核与工作区隔离。

[OS01b Linux 设备独占只读与复核](verification/OS01-read.md) internal/platform/linux/descriptor_linux.go、internal/source/block_open_linux.go、test/readonly.sh。下一步隔离任务目录和交付目录。

[OS01c Linux 设备与写入目录隔离](verification/OS01-placement.md) internal/platform/linux/placement_linux.go、internal/source/placement_linux.go、test/readonly.sh。下一步接入计划、执行与续跑。

[OS01d Linux 只读块设备单源恢复](verification/OS01-source.md) test/readonly.sh、test/blocksource.py、internal/source/guard.go。下一步给存储图加入逐成员的设备授权与重叠校验。

[OS01e Linux 设备与普通镜像组合](verification/OS01-members.md) test/blockmembers.py、internal/source/location.go、docs/STORAGE.md。下一步用 16 个文件系统的原件复核真实内核读取。

[OS01f 16 个文件系统的内核设备对照](verification/OS01-drivers.md) test/blockdrivers.py、test/blockmount.sh、test/fsquality.py。下一步测试退出重开和设备重新挂接。

[OS01g 设备中断与重新挂接](verification/OS01-restart.md) test/blockrestart.py、test/blockmount.sh。下一步组合 MD、LVM 与文件系统读取。

[OS01h 阵列、卷组与快照的设备对照](verification/OS01-stacks.md) test/blockstack.py、test/stack.py、test/siblings.py、test/versionlvm.py。复测保留窗口两端留白，防止宿主自动激活。下一步做跨平台可读文件名。

[OS02a 可读交付名与目录授权](verification/OS02-names.md) test/portable.py、test/fsquality.py。复核跨目录硬链接、命名流、复制限额、并发恢复与离线复核。下一步校验设备计划跨输出盘复用索引。

[OS01i 跨接收盘使用设备索引](verification/OS01-index.md) internal/engine/index.go 与 test/blockindex.py。单独绑定源和工作拓扑，保留老索引判据。下一步复核 ext4 内联目录的原始位置与父链。

[ET08f ext4 内联目录与残留名字节](verification/ET08-inline.md) test/dirinline.py、internal/fs/ext4/inspect_inline.go。原始位置和合成残留分开计数。下一步让普通扫描先验证整组内联目录再登记链接。

[ET08g ext4 内联路径的完整性](verification/ET08-inline-links.md) test/inlinelinks.py。16、17 两版各自索引可用，跨版本拒绝。下一步补指定 inode 的几何、分配与校验证据。

[ET08h ext4 指定编号与卷布局](verification/ET08-inodes.md) test/inodes.py。12 个局部故障不影响邻居，6 个上层故障限制下级字段，继续复核扩展时间、块计量与残留映射。

[ET08i ext4 所有者、时间与块计量](verification/ET08-inode-details.md) test/inode_details.py。旧工具对照未见额外读盘，仍需对照非活动映射槽和手工记录位置。

[ET08j ext4 映射根的声明与残留](verification/ET08-extent-slots.md) test/inode_map.py。核对 4 个长度边界、5 类坏头、10 项冲突和 16 份错误状态。下一步核对 XFS 稀疏计量与交付。

[ET08e.1 隔离 ext4 目录的两次提交](verification/ET08-commits.md) `test/create-directory.sh` 和 `test/directoryhistory.py`。仅在需要相邻提交的两组控制分配方式。若再出现拆分，查提交序号及父目录对应的变化记录，保留原有验收要求。

[CP02g 分开限制写出数据与逻辑长度](verification/CP02-sparse.md) test/payload.py 和 internal/job/payload_test.go。旧 C 限额样本保留原长且末段全零，DRE 明示截止位置。下一步按四种模式逐项对照 ext4 的不同删除状态。

[ET03e ext4 四种方法对照仍打开的文件](verification/ET03-held.md) test/heldmodes.py。最后一次关闭是不同时间点，已复现三份镜像日志模式 3/12 的差距。下一步要求闭合中间态和释放证据。

[ET03f ext4 最后一次关闭后的日志恢复](verification/ET03-closed.md) test/releasedmodes.py。同一卷分别冻结与卸载取样，旧计划和索引要重新生成。下一步核对传统间接页与较早提交中的同一记录。

[ET03g 传统单重间接页的早期提交](verification/ET03-indirect.md) test/closed_indirect.py 与 internal/fs/ext4/earlier_indirect.go。下一步验证多笔目录变化后仍可核实的历史名字。

[ET08k 连续删除和改名后的目录证据](verification/ET08-sequence.md) `test/dirsequence.py` 与 `internal/fs/ext4/inspect_history.go`。带目录历史的计划需按版本 2 重建。下一步验证中间有其他已提交操作时，父页、两个编号和分配状态是否仍连续。

[ET08l 隔着其他提交核实 ext4 目录名](verification/ET08-intervals.md) `test/dirintervals.py`、`internal/fs/ext4/inspect_interval.go`。目录历史计划版本 3。下一步检查传统多级间接块的同笔索引和释放证据。

[ET03h 核实 ext4 双重和三重间接块](verification/ET03-levels.md) `test/multilevel.py` 和 `internal/fs/ext4/earlier_indirect.go`。第 19 版计划及索引须重建。下一步验证解除链接后仍有写入、可通过日志确认内联数据版本的情况。

[ET03i 核实 ext4 解除链接后的内联写入](verification/ET03-open-inline.md) `test/opened_inline.py` 和 `internal/fs/ext4/open_inline.go`。旧计划与索引须重建。下一步为 XFS 普通数据区的已释放文件组建立内容及元数据占用对照。

[XF06g XFS 普通数据区整组释放后的历史片段](verification/XF06-data-release.md) `test/xfsdatareleased.py` 记录删除前位置，核对完整分配变化、12 组日志变体、4 处缺口和 5 个中断点。仅覆盖普通区单段文件。下一步交错分配多个不连续数据段，逐段核对归属与后续复用。

[XF06h XFS 整组释放后的交错多段文件](verification/XF06-fragmented-release.md) `test/xfsfragmented.py` 和 `internal/fs/xfs/data_release_test.go`。使用 `--allow-partial --join-fragments` 可按连续逻辑区间输出。旧索引和计划须重建。下一步核对共享区间的引用计数树。

[XF03a 识别 XFS 共享块和写时复制暂存区](verification/XF03-refcount.md) `test/xfsrefcount.py`、`internal/fs/xfs/refcount.go`。重建旧计划和索引。下一步核对反向映射树的实际文件编号和逻辑偏移，引用计数本身无法确定对象。

[XF03b 从 XFS 反向映射核实物理区间的文件编号和位置](verification/XF03-reverse.md) `test/xfsreverse.py` 和 `internal/fs/xfs/reverse.go`。前版索引和计划需重建。下一步让恢复路径逐段核对所有权，防止当前共享、元数据或未证实的块被作为原文件交付。

[XF03c 导出 XFS 文件前逐段核对当前归属](verification/XF03-owners.md) `internal/fs/xfs/owners.go`、`test/xfsowners.py`。不复用旧计划或索引。下一步对照引用计数树和反向树给出的同区间映射数量，区分相同文件不同偏移。

[XF03d 交叉核对 XFS 引用次数与反向映射](verification/XF03-sharing.md) `test/xfssharing.py`、`internal/fs/xfs/sharing.go`。更换版本后重建计划及索引。下一步单独核对已授权用户属性的名字节、归属、长度与内容，隔离系统属性。

[XF03e 单独提取 XFS 普通文件的内联用户属性](verification/XF03-attributes.md) `test/xfsattrs.py`、`internal/fs/xfs/attributes.go`。只支持属性短表，暂不交付外置值。下一步检查 V5 属性叶与独立值块的身份、归属和缺口。

[XF03f 核对 XFS 属性页和跨块用户属性](verification/XF03-attrleaf.md) `internal/fs/xfs/attrleaf.go`、`test/xfsattrleaf.py`。当前限直接映射的单个属性叶，保留分块缺口。暂不处理多层属性树和已删除属性。下一步核验当前符号链接的短目标和外置目标，输出普通文件。

[XF03g 将 XFS 符号链接目标单独恢复为普通文件](verification/XF03-links.md) `internal/fs/xfs/linktarget.go`、`test/xfslinks.py`。当前 V5 短目标与直接映射的外置目标已验证。下一步对照旧程序的物理 inode 扫描，区分完整释放的旧块和已重用的区域。

[XF04b 按已提交的地址核对 XFS 旧 inode 物理副本](verification/XF04-physical.md) `test/xfsphysical.py`、`internal/fs/xfs/physical.go`。补充 14 组元数据变化、11 组多段缺口、5 个中断点与同卷旧工具对照。下步核对 XFS 分次建立空文件与分配正文，保留整组释放的 181 件标准。

[XF06i 核对 XFS 建立空文件、预留空间和写入的先后顺序](verification/XF06-staged.md) `internal/fs/xfs/staged.go`、`test/xfsstaged.py`。先核对一次、两次、三次同步的强制场景。保留偶发的 53 件未定位记录。下一步验证日志缺失时如何在有预算的只读扫描中识别整组物理旧槽。

[XF04c 在 XFS 日志缺失时独立查找旧物理槽位](verification/XF04-search.md) `test/xfssearch.py`、`internal/fs/xfs/physical_search.go`。额外检查读取预算、局部冲突、历史元数据、5 次中断、原长度未知和估算结果。下一步定位截断前已提交的 XFS 版本，验证旧区间重用与尾部边界。

[XF05b 从仍有链接的 XFS 文件恢复截短前已释放的内容](verification/XF05-truncate.md) `test/xfshistory.py`、`internal/fs/xfs/before_truncate.go`。比较历史文件与当前文件时按实际逻辑区间计分。继续复核改名、硬链接和旧别名时序，不要把历史路径作为当前目录授权。

[XF07c 区分 XFS 旧别名、同名替换与最后一次解除链接](verification/XF07-aliases.md) `test/xfsaliases.py`、`internal/fs/xfs/alias_history.go`、`alias_unlink.go`。续查使用独立目录块的历史名称和单块目录内的名字变化。公共 `NameChange` 的顺序号只在本卷的同一时间线上有效。

[XF07d 从 XFS 在用单块目录的历史版本找回旧名](verification/XF07-block-aliases.md) `internal/fs/xfs/alias_history.go` 核对历史目录页与同次提交的映射。`test/xfsblockaliases.py` 可对照上一驱动。仍需多块、外部日志、父指针和区间交换的独立样本。下一步检查工作区与交付空间不足。

[PF01f 在空间和配额真实耗尽时保留恢复进度与失败原因](verification/PF01-limits.md) `test/storagelimits.py` 复测 24 组边界。需要 4 KiB 页和支持 tmpfs 用户配额的隔离 Linux 环境。确认工作区能否读取已有状态，再决定重开还是续跑。下一轮复核 ext4 已失去名字文件的普通数据块写入。

[ET03j 找回 ext4 删除名字后继续写入普通数据块的文件](verification/ET03-open-data.md) `internal/fs/ext4/open_data.go`、`test/opened_data.py`。核对每个提交的分配状态及同一地址起点，拒绝跨组和未写入等情况。本次不恢复中间值。下一项补传统指针型文件记录的只读诊断。

[ET08k 按编号检查 ext4 传统块指针，区分地址、残留和冲突](verification/ET08-pointers.md) `internal/contracts/inode_pointer.go`、`test/inode_pointers.py`。只在明确选择映射和确认传统布局时解释 15 项。间接项为索引位置，禁止作为正文。独立记录和手工选址尚未验证。下一步处理阵列成员发现。

[MP01a 从整盘分区表发现 Linux MD 成员并核对克隆和重叠身份](verification/MP01-md-partitions.md) `internal/layout/partition/members.go`、`internal/layout/md/partitions.go`、`test/member_disks.py`。仅探测完整分区的固定窗口。新作业显式使用获准切片。相同母盘或可能克隆不自动充当独立副本。下一步让 LVM2 物理卷复用同一分区发现与边界核对。

[MP01b 从分区发现 LVM2 物理卷并核对快照分支与历史版本](verification/MP01-lvm-partitions.md) `internal/layout/lvm2/partitions.go`、`test/pv_disks.py`。按分区找到 PV，独立备份和历史文本分别授权。故障域共享、重复标识、备份未获授权和 27 组错误报告各自验证。后续检查 XFS 多次预留的分配证据。

[XF06j 核验 XFS 分次预留和重复记录后写入的历史文件](verification/XF06-reservations.md) `internal/fs/xfs/reservation_history.go` 与 `test/xfsreservations.py`。每段的首次分配必须唯一。重复记录的每次日志观测单独核实。不能解释为任意扩展、搬迁或保证未覆盖。一次同步的旧异常仍需另查。

[XF07e 核对 XFS 文件改名后分次解除链接、清空和关闭的历史](verification/XF07-held-aliases.md) `internal/fs/xfs/alias_unlink.go`、`test/xfsheldaliases.py`。完整分配和释放、同一段映射、同一父目录下的两个有序名字共同佐证被清空的槽。新布局不开放整组释放。下一步核对 ext4 文件仍处于打开状态时的多段写入。

[ET03k 恢复 ext4 最后一次关闭前分散在多个区域的写入](verification/ET03-open-fragments.md) `internal/fs/ext4/open_fragmented.go`、`revoked_data.go`、`test/opened_fragments.py`。区分连续覆盖的多段写入与单块正文后续撤销。前者逐组查分配，后者仅凭外部原件摘要校验完整正文。完整旧能力对照仍未通过。下一步核对分区内阵列上叠加 LVM 的检查入口。

[MP01c 从已完成的分区检查生成可复核的 MD 阵列配置](verification/MP01-md-compose.md) `pkg/dre/compose.go`、`internal/layout/md/array.go`、`test/compose_md.py`。只提取明确点选的完整干净阵列。下一计划绑定每个成员的探测结果，使用前仍需检查源。已能直接生成卷组检查输入，逻辑卷选择还需编写配置。

[MP01d 按卷组版本和目标逻辑卷生成恢复配置](verification/MP01-lvm-compose.md) `pkg/dre/compose_lvm.go`、`internal/layout/lvm2/proposal.go`、`test/compose_lvm.py`。用 `--vg-digest` 和 `--lv` 选择，输出只含该组依赖和目标视图。下一步核对跨层组装凭据与保存的计划。

[MP02a 按计划复核保存的阵列与逻辑卷组装记录](verification/MP02-assembly-records.md) `internal/job/assemblies.go`、`internal/layout/md/validate_partitions.go`、`test/assembly_records.py`。按观察重算阵列，逐一核对主视图和附属分支。新生成的卷组配置带 `mapping_digest`。下一步精简交给调用方的选择信息并计量文本成本。

[RU03f 从已保存的检查中分页选择阵列和逻辑卷](verification/RU03-storage-choices.md) `pkg/dre/choices.go`、`test/storage_choices.py`、`test/storage_choice_tokens.py`。页间绑定计划与观察摘要。仅选择步骤计量，检查名称也需要授权。补充分组定位和调用端分页实测。

[FC03b.1 按 MPF 索引和每帧结束位置恢复连续 JPEG 多图文件](verification/FC03-multi-picture.md) `internal/validate/binary/mpf.go`、`test/picture_index.py`。三标签、连续的 2 至 64 帧索引，逐帧验证。后续补有独立属性表的多帧、含间隔布局及其他生成器实测。

[FC09i 复用文件雕刻标记并重新检查内容和交付范围](verification/FC09-index.md) `internal/engine/discovery_index.go`、`test/discovery_index.py` 及 `test/discovery_device.py`。在指定测试机设置 `DRE_PRIVATE_MOUNT=1` 验证块设备。保留原索引目录供续跑。继续评估更大标记集的检查点成本。

[RU03g 按原件摘要离线查找交付回执，区分整件、片段和假设](verification/RU03-receipt.md) `pkg/dre/receipts.go`、`test/receipt_lookup.py`、`test/receipt_tokens.py`。回执始终反映当时状态，分页沿用首次观察摘要。对照实验需另计模型输入输出、缓存、重试及人工步骤。

[BM03a 用同一份独立答案对照专用脚本与 DRE 的首次恢复、追问和续跑](verification/BM03-reuse.md) `test/reuse_drill.py`、`test/reuse_case.py` 和 `test/gzip_control.py` 先核对位置、重复件、内容与已提交实物，再计执行成本。`test/reuse_tokens.py` 仅离线分词。后续补同模型同档位的真实调用计数及独立大样本。

[NT05d 按已验证的表前缀接续 NTFS 主文件表](verification/NT05-linked.md) 先读 `internal/fs/ntfs/table.go` 和 `test/nttable.py`。主副记录一致后逐段定位，校验扩展记录位图、系统流和整段分配。已验证一至两条扩展记录。非驻留表属性列表和自然分裂样本仍需另验。

[NT05e 跨簇读取并保留 NTFS 主文件表的外置属性列表](verification/NT05-external.md) 查 `internal/fs/ntfs/table.go` 的 `tableList` 和 `test/ntexternal.py`。先确认完整列表的内容长度，再交叉检查整簇分配，不能将列表的空余部分用作文件。自然分段样本及跨记录的位图仍需补充。

[PF01g 核对 16 TiB 之后的交付位置和整张稀疏镜像的读取量](verification/PF01-large.md) `test/large_image.py` 常规跑四条大偏移路径、两段同文异位授予区间与整张 4 GiB 加 513 字节的稀疏镜像。单独设置 `DRE_TIB_SCAN=1` 才扩大至 1 TiB 加 513 字节。全量逻辑读取与实盘性能分开。

[PF01h 在核对来源时同步查找文件标记，减少一次全范围读取](verification/PF01-scan-with-hash.md) 新计划可用 `Request.ScanWithHash` 或 `--scan-with-hash`，保持默认分批模式。先看 `hash_discovery.go` 与 `test/scan_hash.py`。需限定扫描起止块、预先匹配成员摘要、设置扫描计时或从索引重开时采用对应的独立入口。

[ET03l 区分 ext4 最后一次关闭前写入的稀疏区和数据缺口](verification/ET03-open-sparse.md) `internal/fs/ext4/open_fragmented.go` 与 `test/opened_sparse.py`。分别检查逻辑末尾、分配计数和物理前缀。只认最多四段已写入数据之间、有连续证据的完整稀疏块。部分恢复时不要把不可读块或新占用块补零。ET03k 的单段撤销差异仍待解决。

[IT04a 让各平台复用同一批文件系统镜像、缺口与结果基准](verification/IT04-replay.md) 用 `test/platform_pack.py` 生成带全包摘要的合成样本。用 `test/platformcheck` 在各个已获准的原生环境重跑。要求相同样本包、同次代码构建和相同策略。独立核对 JFFS2 与本次读取视图有关的标识。仍需原生三平台实测、原始设备和多层存储矩阵。

[GA01a 离线重建五个目标并核对程序、依赖和版本清单](verification/GA01-build.md) `test/build_matrix.py` 只生成待核对的测试产物。核对 SHA-256、工具链、系统导入、项目与工具链声明及原生运行记录。回退时保留旧程序和旧工作区，避免新旧版本改写同一作业。缺少许可证判定、跨平台实测或签核均保持未发布状态。

[NT04c 分别报告 NTFS 失去的文件名和数据流，复验删除后的混合流](verification/NT04-deleted-mixed.md) `internal/fs/ntfs/list.go` 分开统计未绑定的名称条目和数据流组。`test/ntmixed_delete.py` 以实际删除前后两份卷核对名称和 19 条流。原路径未经证实时不可凭正文摘要扩大目录权限。升级时重建计划和索引，继续补原生 Windows 样本。

[MP01e 从直接指定的 MD 成员生成阵列配置](verification/MP01-md-direct.md) `pkg/dre/compose.go` 区分直接成员和母盘分区。前者保留已授权的物理起点，不再叠加切片。`test/compose_direct.py` 与 `test/compose_device.py` 检查成员顺序、拒绝条件、中断和设备重连。选定配置仍需创建计划。

[MP01f 逐槽确认缺失的 MD 成员并验证重建范围](verification/MP01-md-missing.md) `--missing-slot N` 从 0 开始，可重复。`missing_slots` 仅对符合条件的降级阵列显示，`can_compose` 继续表示不加选项时能否生成配置。`test/compose_missing.py` 有独立布局和缺盘重建量，程序仍按实际读取区分缺失和重建。

[PF01i 逐次核对 16 个文件系统驱动的来源读取区间](verification/PF01-read-windows.md) `test/fsquality.py` 对每个驱动调用 `test/trace_files.py`。`test/trace_reads.py` 独立核对请求范围、返回长度、窗口覆盖及累计读取量。观测缺失要作废，不能跳过未分类记录。新驱动执行同一套测试，需具备 Linux strace。

[XF07f 核对 XFS 最后两个硬链接和同名替换后的完整映射](verification/XF07-final-names.md) `internal/fs/xfs/final_names.go` 从相邻目录记录核对最后两个硬链接、接管目标名的现用文件和独立分配证据。运行 `test/xfsfinalnames.py`，可用 `--previous` 对照 29 版并核实旧索引不能复用。多块目录、父指针和非单段映射仍需独立验证。

[ET03m 恢复删除后仍在写入且首尾存在稀疏区的 ext4 文件](verification/ET03-open-boundaries.md) `internal/fs/ext4/open_fragmented.go` 的 `verifyFixedEdges` 要求首部或尾部有空洞时记录的大小和已写区段映射完全不变。`test/opened_edges.py` 独立比较原件和空洞。升级重建计划与索引。ET03k 的单块撤销差异仍保留。 仅首尾空洞的固定多段布局还允许有上限的多次计数增长，须保留中间内容未知。

[ET03n 区分 ext4 删除后仍在写入文件中的预留区、空洞和正文缺口](verification/ET03-open-unwritten.md) `committedEditRoot` 将预留状态纳入删除前后各版本的固定映射。保留块参与分配和释放核对，仅已写区段可用作内容来源。见 `test/opened_reservations.py`。升级后重建计划和索引。未覆盖预留状态变化和外部树。

[BM01a 将五类对照输入和答案分开留存并演练逐件核对](verification/BM01-holdout.md) `test/blind_pack.py` 独立制样。用 `test/blind_roundtrip.py` 在临时副本演练。未启用的留样输入与答案分档保管，先核对 BM01a 公布的摘要和评测方案。三方参数、实际许可、操作记录、盲评及完整场景尚未验收。

[SN02c 核对精简快照的硬链接、目录筛选和逐成员读取范围](verification/SN02-thin-scope.md) `test/thin_scope.py` 结合两个 PV 的系统调用与独立映射检查 S44。`--directory` 限制交付，完整报告仍按整份任务的权限保管。向目录级调用方提供经过筛选的 `versions` 结果。继续补传统快照、跨池和多层介质。

[SN02d 核对传统快照的同号改写、独立同文文件和逐次来源读取](verification/SN02-classic-scope.md) `test/classic_scope.py` 根据独立的例外表、原始卷和预期正文，检查每份视图的物理来源、交付范围和预览。先核对原始版本专属块，再对照 `versions`。完整报告只供有权查看整项任务的人员使用。后续复核读错和大范围连续读取。

[IO01a 隔离整次请求读错的坏区并逐个文件系统核对恢复结果](verification/IO01-read-failures.md) 检查 `internal/content/read_failures.go` 和 `test/read_faults.py`。同一故障分别通过临时测试读取器和显式缺口输入。只在隔离实验机运行，正式程序不含故障注入。遇到新缺口请重新规划，勿将旧断点视为完整版本。

[XF07g 复核 XFS 最后解绑后多次清空记录和未变化的正文映射](verification/XF07-clear-history.md) `test/xfsclearhistory.py` 对照写入前有无空记录、关闭前增加一至两次空状态提交。按 XF07g 检查三张重复试验留样，另跑 `test/xfsfinalnames.py`。设置 `DRE_XFS_EVIDENCE` 可在隔离目录保存指定试验的失败输入。版本 30 是中间检查点。

[LV03a 合并传统快照连续未改写区的读取，逐项核对物理来源和交付](verification/LV03-origin-reads.md) `test/classic_scope.py --previous` 对照同镜像上两版程序的实际读取和交付。`test/classic_time.py` 另做无跟踪的暖缓存耗时采样。继续验证与阵列组合时是否保留重建依据及读取边界。

[XF06k 核对 XFS 整组注销与下一笔事务完成的空间释放](verification/XF06-deferred-chunk.md) `test/xfsdeferred.py` 在卸载后的合成卷上构造相邻提交，核对 64 个对象的恢复依据。修改释放标识、范围或计数时整组退出，独立对象仍可查。参见 XF06k 的成对记录、已知限制和旧版对照。

[XF06l 按实际提交边界核对 XFS 目录与空间证据](verification/XF06-fixture-evidence.md) `test/xfsdeferred.py` 在可用的相邻记录上开始验证，造样条件不成立和恢复失败分开记录。`test/xfsblockaliases.py` 先核对原始卷的证据，再逐处破坏目录项。区分只缺旧名与文件不可交付。

[MP02b 逐段核对缺盘 MD 阵列上的传统快照与目录恢复](verification/MP02-classic-stack.md) `test/classic_stack.py` 根据写入时的原卷、快照和阵列编码计算整卷摘要及每段依赖，`--previous` 可对照优化前程序。按例外表所在区间和数据落点核对额外故障，多处缺失按文件逻辑偏移累计。

[ET03o 找回删除后写入预留区的 ext4 文件](verification/ET03-filled-reservations.md) `test/opened_filled.py` 核对预留区的首尾、内部和独立数据段，检查写入前后的逐块位置、最终释放、缺口、旧索引与六处恢复。单次变化、分段转写和移动仍未支持。升级到 `ext4/28` 后重建计划与索引。

[NT03c 单独选择 NTFS 文件时保留已观察到的区间重叠](verification/NT03-filtered-overlap.md) `test/ntselected.py` 使用删除后复用又释放的同一卷，比对对象号、候选 ID、摘要、预览、索引、回执与六处中断。查看 `ntfs_mapping_before_selection` 和 `ntfs_shared_mapping`，别把未标记解释为历史独占。`ntfs/10` 需重建计划和索引。

[ET03p 核对删除后部分写入的 ext4 预留区](verification/ET03-partial-reservation.md) `test/opened_slices.py` 核对只写 73 字节、非对齐文件尾、稀疏区以及与邻段合并。保留的 27 个未写区段分别核对残留内容与读取缺口。需要重建 `ext4/29` 计划和索引。

[XF07h 核实多页 XFS 目录中的旧名与最后一次解绑](verification/XF07-leaf-history.md) `test/xfsleafnames.py` 逐件对照改名、最后两个硬链接依次删除及同名接管，核对未记入日志的第二页、失配、目录筛选、离线索引与中断。历史名字不授予路径权限。升级到 `xfs/33` 后重建计划及索引。

[IT03a 核对缺盘阵列上两份精简快照的实际读取与交付](verification/IT03-thin-stack.md) `test/thin_stack.py` 从独立写入的精简池和阵列逐段计算来源。缺映射页、缺分配位图和两个故障同时发生要分别检查。`--previous` 可在同一张卷上对照 44 份报告与交付。

[SN02e 在精简卷连续取值时保留每个块的映射依据](verification/SN02-thin-contiguous.md) 用 `test/thin_scope.py --previous` 逐位置比较三份精简视图，`test/thin_stack.py --previous` 复核同一输入的阵列证据。`test/classic_time.py --thin` 在无调用跟踪时交替计时。合并读取后仍逐块保留映射来源。

[IO01c 在单次恢复任务内复用已清空的读取缓冲区](verification/IO01-job-buffer.md) 先看 `test/classic_time.py` 的 5 组暖缓存对照和 `test/thin_scope.py --previous … --same-calls` 的逐位置记录。独立 ReaderView 不留备用区。回调只借用数据，保留时必须复制。

[IO02a 复用索引前识别明确的 LVM 选择冲突](verification/IO02-index-volume.md) `test/index_volume.py` 与 `test/thin_stack.py` 核对错误快照和批准范围。`index_scope` 只保存已批准计划，不产生卷摘要或可用索引。改选正确视图后创建新计划。

[IT03b 在轮转校验阵列的精简快照中核对 NTFS 多流恢复](verification/IT03-ntfs-thin.md) `test/ntthin_stack.py` 在两份快照只差 197 字节的情况下核对 NTFS 多流、镜像记录、压缩输入和各底层来源。按范围交付，单独选中受损流时仍需部分恢复授权。

[NT05f 恢复记录位图分散在扩展记录中的 NTFS 文件](verification/NT05-record-bitmap.md) `test/nttable_bitmap.py` 先确认主文件表，再定位记录位图的首段和续段。用 4,160 条记录核对高位命名流及故障隔离。延伸段的分配尾部属于系统区。旧计划及索引需重建，留存旧结果。

[PF01j 逐线程核对读取记录不完整时的判定](verification/PF01-thread-observation.md) `test/trace_completeness.py` 单独核对重测边界。不能把观测作废计作通过，不能丢掉某行后沿用其余计数。无独立读量时不适用。

[IT03c 在两个精简快照和原卷中区分 XFS 同名文件与共享块](verification/IT03-xfs-thin.md) `test/xfsthin_stack.py` 覆盖三硬链接、改名后删除、重建同名对象和仍被克隆文件持有的数据。缺口跟随所选快照的映射，目录查询只采纳有证据的现存链接。

[ET03q 恢复 ext4 删除后分两次写入的预留区](verification/ET03-staged-reservation.md) `test/opened_staged.py` 核对转换后还有独立版本、相邻合并、反序、短写、稀疏和完全填满。缺任一确认或根转为外部树均不推断。升至 `ext4/30` 后重新生成计划及索引。

[NT03d 从 NTFS 小目录独立取回名称线索](verification/NT03-resident-index.md) `test/nt_index.py` 在 512 至 4096 字节簇上比较目录键与损坏的文件记录。仅作名称线索，不能单独用于选目录。外置索引未纳入本轮。升级到 `ntfs/12` 后请重建计划和索引。

[NT03e 从 NTFS 大目录的有效索引页取回名称线索](verification/NT03-directory-pages.md) 外置索引页须明确选择 `--method directory-index`。分支与叶页合计提供 20 条名称线索，152 组异常不依赖错误关联。仅有线索的对象不能按目录交付。升级到 `ntfs/13` 后请重建计划和索引。

[IT03d 验证快照中雕刻结果的归属、去重及缺段交付](verification/IT03-carve-thin.md) `test/carve_thin.py` 联合检查 ext4、PNG 和 Lucene。分配位图缺失时，12 次均保留候选且不交付。与已删除文件重合的 PNG 只交付一次。核对成员读取、未选快照、双校验和片段偏移。

[FC09j 让文件系统与雕刻混合任务复用已定位的标记](verification/FC09-mixed-index.md) `test/mixed_index.py` 核对 20 组普通镜像、18 组缺盘快照、工作记录与 13 个中断点。`+mixedindex/1` 只复用标记。先核实来源，重新枚举文件系统和评估归属。纯雕刻、文件系统和混合索引不可互换。

[XF06m 核对 XFS 同一提交中的释放完成和下一项意图](verification/XF06-shared-completion.md) `test/xfssharedfree.py` 核对三笔相邻提交、两对不重叠释放、28 组矛盾和五处中断。历史信息仍按部分可信处理。保留已交付的文件和回执，使用 `xfs/34` 重建计划、索引。

[FC09k 从纯雕刻和混合索引按候选 ID 交付](verification/FC09-index-selection.md) `test/marker_selection.py` 核对选取和取样、写入上限、12 种记录不一致及 9 处中断。`+index-selection/1` 保留完整证据清单，`selection_excluded` 标出未选项。不要把全体候选的等级当成交付结果。

[RU03h 离线分页只返回本次选取的候选](verification/RU03-selected.md) `test/selected_page.py` 查已选项分页，包括无回执、作业未完成和记录变化。`test/selected_tokens.py` 对照全报告、全量分页、已知行号、筛选分页和独立投影。五种规模各跑三次，完整回答相同问题。

[RU02a 按物理来源限制读取速率](verification/RU02-source-rate.md) `test/source_rate.py` 按成员逐次核对系统调用大小、位置及时间。`internal/content/read_rate_test.go` 用虚拟时钟检查同成员共享、取消退款、失败重读和独立推进。按申请字节节流，累计预算计实际返回。

[FC02a 分片并行读取与跨界签名归并](verification/FC02-shards.md) 先用 `test/search_shards.py` 核对 80 个跨界文件的顺序、原件和读取量，再核对双盘条带、缺盘精简快照及七处中断。运行 `TestShardedSearchCoverage` 要求各读取器同时进入视图，直接检查无重复和遗漏。

[JB02a 建立可跨视图复核的分段指纹](verification/JB02-batch-index.md) 先看 `internal/carve/regions.go` 的区间计算和 `test/batch_index.py` 独立重算。分段记录只在索引完成时提交，表内仅保存摘要，旧任务续跑和 `--from-index` 的同一来源要求保留。

[JB02b 切换镜像时只重扫变化的签名区域](verification/JB02-index-refresh.md) 从 `test/refresh_index.py` 的 `reads` 复核 4 种路径及每次读取，再查 `changes`、缺失旧索引和 7 处退出。沿用工作根和逻辑授权区间，旧索引必须带分段表。新任务不能继承交付资格。

[JB02c 在缺盘阵列上连续切换精简快照并更新索引](verification/JB02-thin-refresh.md) `test/refresh_thin.py` 核查跨三份逻辑视图的连续更新、额外缺口与复原、旧报告不变及不同阵列间迁移。区分签名位置、当前逻辑内容和实际参与重建的物理成员。

[JB02d 在来源指纹读取中增量匹配签名](verification/JB02-stream-refresh.md) `test/stream_refresh.py` 比对五条读取路径、缺口、重组快照、预算、跨版本和恢复进度。组合模式上限 2 TiB，签名窗口最多 64 MiB 加 255 字节。需要按批次续跑时只用 `--refresh-index`。

[JB02e 量化索引更新的计算与读取成本](verification/JB02-refresh-profile.md) `test/stream_profile.py` 在普通合成文件上比较四条路径。按开启规则数、变化段比例分别记录 CPU 和读量。审查对照时保留单次全量搜索及生成同类索引两种基线，不能将这一轮实验解释为实际设备耗时。

[JB02f 在只读回放中隔离无法还原的旧区间](verification/JB02-masked-replay.md) `pkg/fsdriver/replay.go` 和 `examples/replay`。以独立数组核对临时视图与出库前映射。驱动仍须验证事务、判定撤销和标出没有旧副本的位置。

[JB02g 按指定提交恢复 ext4 文件](verification/JB02-ext4-point.md) `ext4/31` 需要重建旧计划及索引。`test/replay_point.py` 验证序号回绕、物理环回绕、撤销、后续覆写、原位残留和部分交付。显式时点不授权目录，不接受不完整的活动链。

[JB02h 核对回放点切换与三种作业的中断恢复](verification/JB02-replay-isolation.md) `test/replay_isolation.py` 检查四盘物理偏移、三份索引的交叉选择、被中断作业和独立新分支共存。每次续跑都比较原件、版本、交付及后开的独立分支。

[IO02b 提前拒绝与索引不一致的回放点](verification/IO02-replay-scope.md) `test/replay_scope.py` 比较文件和条带成员上的回放点。只有完整旧记录、计划及索引标识一致才允许提前拒绝。不同的方法、失效的索引和正确选择仍须核验当前输入。

[JB02i 先查询已提交的恢复点](verification/JB02-replay-catalog.md) 用 `test/replay_catalog.py` 检查序号回绕、物理回绕、长日志、非连续结果和断点。查询不产生候选或可交付的授权。选定后以 `--replay-at` 另建计划，仍须核验来源与证据。

[ET05c 核对两盘共同状态并列出外部日志提交](verification/ET05-external-window.md) `test/replay_device.py` 独立遍历内核日志并对照 12 组查询。先重验 23 个无窗口样本，再复验内部日志与干净外部日志。固定元数据必须存在共同提交，不能用回放后的版本证明配对。

[ET05d 按外部日志提交恢复 ext4 文件](verification/ET05-external-replay.md) 升级至 `ext4/32` 后重建计划和索引。先用 `test/external_replay.py` 对照三种块大小、不同时间点、内联和重名地址。再核对不同版本的计划和索引双向互拒。

[IT02c 在共享 RAID5/6 的独立逻辑卷上回放外置日志](verification/IT02-replay-raid.md) 同组 LV 的上游含 MD 时重建计划和索引。先跑 `test/replay_raid.py` 核对两时点、四种读取路径、共享校验行和额外的 73 字节缺口。

[IT02d 共享阵列的日志替换与中断恢复](verification/IT02-replay-resume.md) 用 `DRE_RESTART_TEST` 运行 `test/replay_members.py`。分别比对保持来源时的回执与每个中断点，及来源变化后冻结的工单、发布物、索引。

[IT02e 共享 RAID0 和 RAID10 上的外部日志回放](verification/IT02-replay-stripes.md) 含 MD 的同组 LV 再增加 `lvm-md-stripes/1`。重建这类计划和索引。先重跑 `test/replay_stripes.py` 的十组布局、八次拒绝、五组读取异常及原有校验行样本。

[ET05e 逐个核对同一页上先后发生的截断和空文件删除](verification/ET05-per-inode.md) 升级到 `ext4/33` 需重建含 ext4 的计划及索引。先跑 `test/replay_zero.py`，逐提交复核普通、内联、空文件、后续分配变化和冲突报告。只有明确选择提交或外部活动日志绑定的最后提交才沿用本项。

[ET05f 内部日志连续截断三个文件后的恢复与续跑](verification/ET05-internal-truncations.md) 运行 `test/replay_truncations.py`，确认最后一次只改相邻文件时仍保留三件正文，复核转义、稀疏零、缺段、空件方法及四成员的物理来源。

[NT05g 恢复主文件表和记录位图共用扩展记录的 NTFS 文件](verification/NT05-packed-records.md) 运行 `test/nttable_packed.py`。核对普通记录、命名流、删除、备用引导和中断续跑。共享记录的两个属性必须各有唯一实例号，不能放宽到包含未知属性的记录。

[NT05h 在缺盘阵列的两份精简快照中核实分段 NTFS 记录位图](verification/NT05-split-pairs.md) `test/nttable_pairs.py` 比较独立原件、普通镜像与 MD 上的两个薄快照。单列完整、错选卷、高位记录、位图字节、共享记录和无关分支的缺口。两个级别共中断 10 次并续跑 20 次。

[MP01g 按独立采集清单核对物理成员](verification/MP01-capture.md) 物理窗口必须显式填写，核对范围可能大于上层选区。先审阅清单，再一次批准计划。`test/capture.py` 检查跨批次、来源重复、组合索引与中断。报告 `capture_matches` 只说明字节与清单相符。

[QA06b 逐驱动验收采集范围和交付依据](verification/QA06-captures.md) 在 FS05 的双副本区间用例中逐个启用采集核对，包含 Btrfs 和联合视图附件。先验证当前逻辑和物理摘要、来源位置、输出字节，再换错摘要、替换批次或去掉清单并请求复用索引。

[MP01h 核对缺盘阵列到逻辑卷的采集依据](verification/MP01-capture-md.md) 执行 `test/capture_md.py`。检查阵列清单、卷组清单及最终交付三个作业各自的物理开销。按元数据中的盘位核对，不按输入路径排序推断。

[MP01i 实测快照物理校验的额外读取范围](verification/MP01-capture-snapshots.md) 执行 `test/capture_snapshots.py`。每个作业对照逻辑摘要与整段物理核对。逐字节验证范围和读取次数，并以同路径、不同核对选项的计划测试授权隔离。

[IO02c 提前拒绝采集清单不一致的索引](verification/IO02-capture-scope.md) 执行 `test/capture_scope.py`。确认清单冲突及索引封存记录后才能零读拒绝。摘要匹配不能代替完整检查。普通文件索引的复用和跨批次签名增量更新分别验收。

[RU03i 跨作业按文件名、后缀和大小找版本](verification/RU03-find.md) 执行 `test/versions.py`、`test/versionmatrix.py` 和 `test/versionlvm.py`。同一候选的匹配别名合并显示，字节范围按逻辑大小。按顺序保存所有作业及快照摘要，分页时固定。

[RU03j 核对全部文件系统的离线名字查找](verification/RU03-find-matrix.md) `test/fsquality.py` 在原有版本验收上检查每个名字、流、目录、长度和摘要，包含 26 个 FAT 短名。`test/selected_page.py` 检查未选行的隔离。

[RU03k 精简版本查询并计量按名字找回文件的回复](verification/RU03-brief.md) `test/find_cost.py` 分五组核对原件，传 `--tokens` 在已有离线词表时跑三轮。`hits[].source` 指向本页完整 `sources`，核对摘要时按相同检查点去掉 `--brief`。

[XF03h 校验 XFS 多叶索引后找回用户属性](verification/XF03-attrtree.md) `test/xfsattrtree.py` 检验一层或两层名字索引、分裂后带空洞的属性页、同层双向指针与外置值。`--method user-xattr` 须单独指定并允许存活文件。

[XF03i 从分散的 XFS 属性映射树恢复交错属性值](verification/XF03-attrbmap.md) `test/xfsattrbmap.py` 用系统读回结果和卸载后的独立物理映射核对。命名树和属性映射树按不同页身份检查。升级后重建 XFS 计划与索引。

[XF03j 跨批次保留已核实的属性位置并在重开时重读](verification/XF03-attrreads.md) `test/xfsattrreads.py` 可传上一步 XFS 36 程序对照。核对实际读取、授权、索引取回和重开另读。读取减少量只计同一进程顺序遍历。

[FC03e 中央目录丢失时逐条保留可核验的 ZIP 本地记录](verification/FC03-zip-entry.md) `test/zip_entry.py` 可传旧版对照。成果是本地头和原有编码字节，按原始记录摘要选取。需要完整 ZIP 时仍选 `--driver zip`。

[FC03f 按实际解码终点和尾部描述符找回流式 ZIP 成员](verification/FC03-zip-stream.md) `test/zip_stream.py` 可传 `zip-entry/1` 程序。按解码位置检查 12、16、20、24 字节描述符。无确定边界的流式 STORE 暂不交付。

[FC03g 在内存中核实并展开一条独立的 ZIP 记录](verification/FC03-zip-decode.md) 在 `pkg/filecheck` 运行 `TestZIPDecodeExamples`，以完整 ZIP 的读出内容核对拆下的本地记录。读取已交付文件时还须核对回执。单件与展开各不超过 64 MiB。

[FC03h 从原作业的完整回执离线核对 ZIP 成员正文](verification/FC03-zip-receipt.md) 用 `test/zip_content.py` 核对授权、实物与两个摘要。源可离线，默认只返回说明与摘要。必须另加 `--include-data` 才返回 `data_base64`。

[FC03i 按已知原件核对丢失目录的 XML 文档和 JAR 成员](verification/FC03-zip-documents.md) `test/zip_documents.py` 区分原始记录与正文。设置 `DRE_JARS` 可核对测试环境中已有的两份 JAR。名字和成员顺序由完好原件提供给评测端。

[IT04b 用同一组阵列镜像核对重组字节与交付范围](verification/IT04-storage.md) `platformcheck -storage` 校验指定 MD 包的成员、选盘、逻辑摘要、缺口和交付。两次 Linux 重放和 20 个反例不代替三平台验收。

[IT04c 区分 LVM2 当前读零、快照旧数据与不可读区间](verification/IT04-lvm.md) 沿用 `platformcheck -storage`，使用独立的 `dre-lvm/1` 测试包。普通、传统快照和精简快照检查期望映射与物理成员前缀。采集批次的一致性未证实。

[IT04d 对照同一份缺盘阵列、精简快照和四类文件交付](verification/IT04-thin-stack.md) 用 `storage_stack_pack.py` 生成同一份 S45 包，固化阵列、精简快照和驱动版本。交付总量包含独立证据的重复内容，按已知原件单列。只完成 Linux amd64 原生执行。

[XF07i 从 XFS 多叶目录取回同一提交中的历史名称](verification/XF07-node-history.md) 运行 `test/xfsdirnode.py` 对照 540 个填充硬链接、非 UTF-8 名称及同名替换。历史名字不提供目录权限。升级需重建 XFS 计划与索引。

[XF07j 从 XFS 多叶目录的连续提交中补回后续改名线索](verification/XF07-node-updates.md) 先核对 `test/xfsnode_updates.py` 的目录扩展、连续更新和 15 项单独损坏，再按 `test/xfsdirnode.py` 复核原名与交付。升级需要重新生成 XFS 计划和索引。

[NT05i 从分散的 NTFS 卷位图记录恢复文件](verification/NT05-volume-bitmap.md) 用 `test/ntvolume_bitmap.py` 复核卷分配位图、主文件表记录位图和大簇镜像。外置列表新占用删除数据时保留其余片段，位图记为空闲不证明原件仍在。

[NT05j 逐簇核对分段 NTFS 卷位图与删除位置](verification/NT05-volume-usage.md) 先用 `test/ntvolume_usage.py` 复核卷位图。只把 14 版可执行文件作为可选第二个参数。查询结果分别核对当前占用与历史记录，保持目录和交付为空。

[NT05k 从大簇 NTFS 镜像核对卷位图记录](verification/NT05-bitmap-mirror.md) 升级后重建计划、索引。单独选择 `bitmap-mirror` 核对卷位图记录 6，主引导缺失时可另加 `backup-boot`。运行 `test/ntbitmap_mirror.py`，可选第二参数为 15 版 CLI。

[NT05l 缺盘阵列中的 NTFS 卷位图镜像与删除文件](verification/NT05-bitmap-array.md) 用 `test/ntbitmap_array.py` 对照 4 个不同簇大小的 NTFS 内核删除样本。核对交付时按候选和偏移比较，不能把物理分段当成多份文件。

[BM01b 独立封存五类任务的原始记录与交付实物](verification/BM01-exports.md) 不要动用未开封的留样。在专用实验环境用 `test/blind_dre.py` 重新制样演练。输入、实物和答案各自保存摘要，按实际扫描及组装方式分开。

[BM02a 按原件位置、路径依据和交付状态分别评分](verification/BM02-scores.md) 在专用实验环境运行 `test/blind_judge.py`。评估一批结果用 `test/blind_score.py` 加输入目录、输入摘要、答案摘要、实物目录与封存摘要。未核准保管过程的结果不能用于正式盲评。

[BM02b 逐件核对两次导出，分开扫描方式和人工组装](verification/BM02-pairs.md) 以 `test/blind_pairs.py` 验证双份原始交接。逐项检查条件、得失、路径与误交付。两款商业工具的版本、许可和实际操作仍待单独核实。

[ET08m 只用主卷头和独立 inode 解码 ext4 元数据](verification/ET08-detached.md) 以 `test/detached_inode.py` 对照整卷与独立记录。`--include-live` 明确允许可能在用的元数据。无校验布局另需 `--allow-unchecked`。不能用独立记录授权恢复。

[ET08n 卷头缺失时按 Linux 布局解释单条记录](verification/ET08-raw-linux.md) 运行 `test/raw_inode.py`。无卷头的报告没有已核实的编号、校验或块单位。只有明确传统寻址时可另加 `--assume-classic`，不可据此读盘。

[ET08o 按已知偏移或组内表位置选取一条 inode](verification/ET08-window.md) 执行 `test/inode_window.py`。`--window-start` 与 `--byte-offset` 都相对卷起点。组表模式要求该组的表首块。禁止把手工位置当成经卷头和描述符核实的地址。

[ET08p 区分 ext4 索引根与普通目录页](verification/ET08-index-root.md) 运行 `test/index_root.py`。升级到 ext4/34 后重建计划和索引。目录根与普通叶页分别验算。已释放的三个子目录名仍需独立历史证据。

[ET08q 在多叶索引下核对被删除的子目录名](verification/ET08-index-history.md) 先读 ET08p，再运行 `test/index_history.py`。重建 `+directory-history/4` 计划。当前仅校验最近三次提交内根直接连接叶页的完整布局。原名不能用于授权导出。

[XF03k 按 XFS 分步释放证据取回共享块两侧的数据和改名文件](verification/XF03-shared-retirement.md) 先重建 xfs/39 计划和索引，再用 `test/xfs_shared_retire.py` 强制分开提交。交付已删共享文件两端须显式允许部分结果。保留 IT03c 自然调度测试。不得用克隆或另一个时间点填补中间段。

[IT03e 在缺盘阵列的三个精简卷时间点核对 XFS 分步删除](verification/IT03-split-retirement.md) 按 `test/xfsthin_stack.py --split-retirement` 另测分步释放。检查 37 个完整读取跟踪、三种目录选择、两侧独立缺口和六处中断。原 IT03c 路径仍需独立运行。

[GA01b 离线核验五个目标的单程序实验包](verification/GA01-bundles.md) 先按 GA01a 生成并记录构建清单摘要。`test/lab_bundles.py make` 生成五个独立测试包，`check` 同时核实目标、清单与包摘要，不解包也不执行。对外发布仍待许可复核、原生实测和签核。

[GA01c 保留原作业并用已核对的旧程序恢复六种中断](verification/GA01-rollback.md) 用 `test/offline_switch.py` 在指定实验机重建回退场景。先确认前版程序、退出测试工具与各自记录摘要。旧作业只让旧版接手。实际在线切换、其他平台及旧工具兼容性仍须另验。

[ET08r 核实 ext4 索引目录历史中的空提交](verification/ET08-index-empty.md) 重建 `+directory-history/5` 计划。按 `test/index_empty.py` 核对三个位置的空提交和总上限，再跑 `test/index_history.py` 及原目录用例。未核实的记录仍保留代号。

[ET08s 逐层核对 ext4 活动目录索引和可交付路径](verification/ET08-index-nodes.md) 重建 ext4 计划及索引。在指定实验机运行 `test/index_nodes.py`，可用上一版作为第二个参数。分开核对目录选择、编号选择、缺读位置和回执。旧目录名的日志取证范围单独计算。

[ET08t 用内核创建的两层索引核对 29,002 个文件路径](verification/ET08-index-deep.md) `test/index_deep.py` 核对全部现存文件路径和关联对象。只查页时省略当前名称，另以列表检查文件。中间页、叶页、区段树分开计数。

[XF07k 核对 XFS 目录扩展前后的同一文件及分步释放](verification/XF07-leaf-growth.md) 重建含 XFS 的计划和索引。运行 `test/xfs_leaf_growth.py`，可加 `--previous` 配对 xfs/39。先核对目录扩展前后同名同编号和文件代次，再核对映射及释放。XF07h 的原用例仍须独立通过。

[ET08u 核实 ext4 多层索引中的历史子目录名](verification/ET08-index-branches.md) 使用 `test/index_branches.py` 对照第 5 版，核对中间页、叶页、子目录记录和有效提交。换用 `+directory-history/6` 时重建带历史检查的计划。

[ET08v 减少 ext4 大目录的重复核验读取](verification/ET08-index-reads.md) 运行 `test/index_reads.py` 并传入 ET08u 程序对照总读取量及完整报告。特别保留 4 MiB 日志下证据不足的样本。

[RU03l 离线按原始名字、编号或证据筛选目录诊断树](verification/RU03-directory-hints.md) 运行 `test/directory_hints.py`，另传前版程序可核对未筛选回复的兼容性。筛选只作用于诊断作业，不能作为恢复授权。

[BM03b 实测离线目录筛选减少的回复量](verification/BM03-directory-replies.md) 用 `test/hint_tokens.py --bytes-only` 验证 15 项答案，再用固定版本的离线分词器跑 45 项计量。属于回复量实测，模型调用与人力成本仍待另行验证。

[ET07e 按残留 ext4 映射找回碎片 GZIP 首成员](verification/ET07-gzip.md) 在测试机运行 `test/prior_gzip.py`，同时传旧程序和续跑辅助程序。比对七档块长、重叠记录、同内容不同位置及解压阈值两侧的索引。

[ET07f 核对内核写入和删除的 1,536 段压缩文件](verification/ET07-gzip-kernel.md) 在隔离实验机启用私有挂载造样，运行 `test/prior_gzip_linux.py` 检查 1,536 个位置和 5 张叶的摘要。

[ET07g 核对历史方法清单和参数绑定前后的声明](verification/ET07-prior-binding.md) 先运行 `TestDeclaredScope` 和 `TestPriorExpansionContract`，同时复核新旧两类方法及相同对象返回的情况。ET07f 检查点曾因旧清单中止，须用修订后的源码树跑完整回归。

[ET07h 从分散的 ext4 区段核实 ZIP 原始归档](verification/ET07-zip.md) 用 `test/prior_zip.py` 对照七档布局，特别核对相同数据两种合法结尾及遮断后续的三种情况。ext4/37 需重建计划及索引。

[ET07i 逐段核对内核删除后的 ZIP 及其三个成员](verification/ET07-zip-kernel.md) 在隔离测试机启用私有挂载造样，运行 `test/prior_zip_linux.py` 及 `test/prior_gzip_linux.py` 复核独立映射。

[ET07j 用多种内容证据只读比较旧卷块长](verification/ET07-format-survey.md) 在隔离实验机运行 `test/probe_formats.py`，核对旧版默认报告、逐格式合计和各自单独运行的结果、缺页和断点。显式探测使用 +block-probe/2，旧默认保留第 1 版。

[ET07k 用删除后的实际卷和独立驱动核对块长判断](verification/ET07-survey-kernel.md) 在指定实验机运行 `test/probe_archives_linux.py` 和 `scripts/verify-driver.sh`。只留叶的数据须先独立确认块长，探测不会自动交付。

[XF07l 核对 XFS 区间交换后的现存文件](verification/XF07-exchange.md) 升级至 `xfs/41` 后重建计划与索引。运行 `test/xfs_exchange.py`，另传上版程序可复核拒绝混用。未验证交换历史、未完成交换或组合特性时不要推断旧版内容。

[XF03l 核对 XFS 释放前重复出现的空记录](verification/XF03-empty-checkpoints.md) 升级至 `xfs/42` 后重建计划和索引。执行 `test/xfs_repeated_clear.py` 和 `test/xfsthin_stack.py --empty-checkpoints`。原 IT03c、IT03e 保留独立覆盖。失败时按验证记录留存三份合成镜像及对象标识。

[XF03m 区分 XFS 已删稀疏文件的逻辑空洞和丢失区间](verification/XF03-sparse-retirement.md) 重建含 `xfs/43` 的计划和索引。用 `test/xfs_sparse_retire.py` 检查稀疏正文、目录选择、已删对象、旧计划及缺口。需要原长度和完整的区间依据，不能从当前空闲状态推断零。

[XF03n 区分 XFS 待修复卷的内容与路径可信度](verification/XF03-repair.md) 升级到 `xfs/44` 后重建计划和索引。用 `test/xfs_repair.py` 复验标记、范围和新旧版本。卷有 NEEDSREPAIR 时，按对象或整卷授权取回独立可读内容，结合原件核对。

[GA01d 在重复清空后验证离线切换和旧作业恢复](verification/GA01-checkpoints.md) 使用 `test/offline_switch.py --empty-checkpoints` 追加复验。沿用 GA01c 的旧版程序、退出工具和各自摘要。实际发布和服务回退尚待验证。

[XF07m 逐条核对 XFS 现存路径和父目录指针](verification/XF07-parent.md) 使用 `--method current --include-live`。按 `test/xfs_parent.py` 检查三种布局和逐条授权。xfs/45 仅验证受支持的内联记录，升级重建 XFS 计划和索引。

[XF07n 从独立属性块和索引树核对 XFS 父目录](verification/XF07-parent-trees.md) 升级到 `xfs/46` 后重建计划和索引。用 `test/xfs_parent_tree.py` 核对父目录记录、属性页边界和反向归属。多级或其他布局仍需独立验收。

[XF07o 核对带父指针 XFS 卷的用户属性与链接目标](verification/XF07-parent-streams.md) 升级到 `xfs/47` 后重新生成计划及索引。在指定实验机用 `test/xfs_parent_streams.py` 核对值、命名空间、按目录过滤、续跑。用户属性与链接目标必须分开建作业。

[ET03r 取回解除链接后继续写入的 ext4 单叶索引文件](verification/ET03-open-leaf.md) 升级至 `ext4/38` 需重建计划和索引。用 `test/opened_leaf.py` 核对 15 个关闭前后对照。注意缺读整段日志会减少可核实对象数，不能退回当前索引地址。

[ET04e 内部日志局部缺读时保留能连续核实的 ext4 提交](verification/ET04-retained.md) 升级到 `ext4/39` 后重建相关计划及索引。用 `test/journal_gaps.py` 对照 ext4/38。仅限有有效头位置的正常卸载内部日志。下一步核对缺盘阵列上精简映射的缺读传递。

[IO02d 索引缺口不一致时在读取镜像前拒绝复用](verification/IO02-index-gaps.md) 复验 `test/index_gaps.py` 和 `test/journal_stack.py`。检查 39 组拒绝、21 组对照和 93 组跨层核对。读前拒绝仅限普通文件且完整旧索引可核验。声明有变需重新枚举。

[ET03s 按每笔提交核实 ext4 多页索引及解除链接后的正文](verification/ET03-open-leaves.md) 升级到 `ext4/40` 后重建受影响计划与索引。运行 `test/opened_leaves.py` 和原单页用例。限制 16 张外部页、512 个正文块。深度或分支变化时不能沿此路径推断。

[XF07p 区分 XFS 日志中的有效操作与扇区填充](verification/XF07-log-boundaries.md) 运行 `test/xfspadding.py` 与 `test/xfsleafnames.py`。保留 10 项过渡、27 项冲突检查。只改造样及核验逻辑，无需重建恢复索引。

[XF07q 核对 XFS 跨记录事务中恰好余下 12 字节的边界](verification/XF07-frame-tail.md) 升级到 `xfs/48` 后重建旧计划和索引。复跑 `TestLogHeaderRemainder` 和 `test/xfs_parent_streams.py`。本次不支持跨周期或外部日志的分段续接。

[XF07r 按同一目录记录的实际依赖核对 XFS 失证范围](verification/XF07-shared-evidence.md) 用 `test/xfs_shared_names.py` 重建两份共用目录记录的镜像。保留 `test/xfsheldaliases.py` 普通时序。只改验证，不需要额外升级索引。

[XF07s 用 XFS 未链接链表核对已清空的文件](verification/XF07-unlinked-buckets.md) `xfs/49` 需重建旧计划和索引。复跑 `test/xfs_unlinked_bucket.py` 以及多叶目录故障用例。继续保留同名冲突、槽位重用和证据缺失时的限制。

[XF06c.2e 在已知卷边界内按分配组位置核对 XFS V4](verification/XF06-v4-primary.md) `xfs/50` 需重建旧计划和索引。已知卷边界、主头和全部组头均可核对时可显式使用 `v4-primary`。未知起点、矛盾副本或组头缺失时保留完整调查。运行 `test/xfs_v4_primary.py` 与原版 `test/xfsv4.py`。

[NT03f 从 NTFS 根目录核对缺失的名称线索](verification/NT03-root-index.md) `ntfs/17` 需重新出计划和索引。分别跑 `test/nt_root_index.py`、`test/nt_index_pages.py`、`test/nt_index.py`。注意名称只能提示，系统表必须经独立核对，根索引只能显式启用。

[XF06c.2f 逐层核对 XFS V4 分配树与多记录日志事务](verification/XF06-v4-trees.md) `xfs/51` 需重建计划和索引。运行 `test/xfs_v4_trees.py`、`test/xfs_v4_primary.py` 及 `test/xfsv4.py`。仅扩大分配树和完整首周期事务范围，仍需限制 V4 文件映射和目录布局。

[IX02e 查询 XFS V4 空闲范围并单列保留区](verification/IX02-v4-space.md) `xfs/52` 重建计划和索引。按 `test/xfs_v4_space.py` 复核读范围、9 处组内错误及条带重启。V4 占用查询不授予雕刻权限。仍需单独核查现存文件的映射和元数据归属。

[IX02f 按全卷核对 XFS V4 当前文件和元数据的占用关系](verification/IX02-v4-ownership.md) `xfs/53` 重建计划和索引。复测 `test/xfs_v4_owners.py` 的三态逐块判分、冲突归属、目录选择和条带重启。暂不以当前归属代替历史文件排除或内容证据。

[FC07a.2 在 XFS V4 卷上按当前占用和历史认领排除雕刻候选](verification/FC07-v4-free.md) `xfs/54` 重建旧计划和索引。运行 `test/xfs_v4_free.py` 和 `test/freecarves.py`。`v4-free` 不列目录或输出文件系统对象。它需要完整首周期日志和全卷归属证明，缺证时保持未知。

[XF07t 核对 XFS V4 块目录和旧名所在的合并空槽](verification/XF07-v4-block.md) `xfs/55` 重建旧计划和索引。复跑 `test/xfs_v4_directory.py`，核实当前目录、相邻日志版本、旧记录、编号代次和选择范围。该能力只对 `v4-owners` 生效。

[XF07u 无可用日志时单独查询 XFS V4 目录线索](verification/XF07-v4-slots.md) `xfs/56` 重建旧计划和索引。复跑 `test/xfs_v4_catalog.py`、`test/xfs_v4_directory.py`、原 ext4 目录回归及外部示例。槽记录不提供关联代次或数据出口，仍需另案核对内容。

[FC03j 按扇区分配和流目录恢复 CFB 复合文档](verification/FC03-cfb.md) 复跑 `test/cfb.py`，扩展测试可选用 olefile、xlwt、xlrd。`cfb/1` 不核验工作簿语义。遇到分配矛盾、内部空闲扇区或元数据缺口时保留未定界结论。

[FC03k 交叉核对 BIFF8 工作表位置、记录和共享字符串](verification/FC03-biff.md) 升级 `cfb/2` 需重建旧 CFB 计划与索引。复跑 `test/cfb.py` 和 `test/biff.py`。只核对支持的 BIFF8 结构，保留其他复合文件的原始候选。

[FC03l 在 ZIP 校验过程中核对 XLSX 包和单元格引用](verification/FC03-xlsx.md) 旧 ZIP 计划与索引需要重建。复跑 `test/xlsx.py`、`test/ziparchives.py` 和原有 ZIP 片段及 ext4 前缀回归。CRC 只核验 ZIP 成员，不代表内容或公式正确。

[FC03m 核对 EMF 绘图记录和不同写入器的结束标记](verification/FC03-emf.md) 复跑 `test/emf.py`。普通记录链与受限的非标准尾部分开统计。调色板和图像内容没有整件校验和，需独立摘要。

[RU03m 离线核对多次恢复的交付份数、重复内容与名称冲突](verification/RU03-inventory.md) 复跑 `test/inventory.py --images`。跨页传入首个结果的 `token`。仅核对历史回执，检查当前输出要另跑 `dre verify`。分组不转移路径、可信等级或原件匹配结论。

[RU03n 按摘要定位跨任务的大批量交付结果](verification/RU03-catalog.md) 按 `test/delivery_catalog.py` 复跑复制、崩溃和冲突用例。先保留外部编号，再用 `--check` 复查索引。交付实物仍须独立复读。

[XF06c.2g 主卷头丢失时按有限位置识别 XFS V4](verification/XF06-v4-secondary.md) `xfs/57` 重建旧计划和索引。在相同边界上复测 `test/xfs_v4_secondary.py`、`test/xfs_v4_primary.py` 和 `test/xfsv4.py`。仍需检查任意位置的布局冲突时选 `v4`。

[XF06c.2h 对截短的 XFS V4 卷逐字节区分可读前缀和缺失尾部](verification/XF06-v4-truncated.md) `xfs/58` 需要重建计划与索引。按 `test/xfs_v4_truncated.py` 复验真实输入边界、可选片段、七处中断。另跑 `test/xfstruncated.py` 与 `test/xfs_v4_secondary.py`。只有一份次级根编号时仍不给出候选。

[XF07v 跨多个数据页核对 XFS V4 目录和旧名](verification/XF07-v4-leaf-directory.md) `xfs/59` 重建计划和索引。复跑 `test/xfs_v4_leaf.py`、短目录和单块目录、ext4 与外部示例。核对索引位置和摘要、每页序号、跨页失效哈希冲突，不能据此授权导出。

[XF07w 核对间接映射的 XFS V4 多页目录](verification/XF07-v4-map-leaf.md) 升级到 `xfs/60` 需重建计划和索引。用 `test/xfs_v4_map_directory.py` 对照各 472 个原始文件名与 `xfs_db -r`，核对全卷归属、间接页复读与错误隔离，再跑旧的直接映射目录测试。

[FC07a.3 按顺序核对大批分配记录，只保留相关候选的首个阻挡区间](verification/FC07-carve-partition.md) 升级到 `xfs/61` 需重建旧计划和索引。复跑 `test/xfs_v4_ranges.py`，以 `xfs_db` 和创建时的 FIEMAP 核对。保留通用重叠检查和原有历史认领。局部异常不得沿用先前判断。

[IX02g 按字节范围汇总当前分配，保留未知、冲突和连续空闲统计](verification/IX02-allocation-profile.md) 升级到 `xfs/62` 重建计划和索引。复跑 `test/allocation_profile.py`。大卷只对声明完整有序覆盖的诊断方法启用逐段统计，缺证或冲突仍计入对应栏。明细与历史查询另做。

[IX02h 从作业记录离线查询空间总量和空闲较多的区间](verification/IX02-allocation-brief.md) 用 `test/allocation_brief.py` 复验明细重算、已存摘要、成员哈希、分区、缺口及过期快照。按 `snapshot` 锁定同一版本。快照来自受信的工作目录，`checked_now=false`，不能据此认定原盘未变或文件内容可恢复。

[XF07x 核对旧版 XFS 大目录的多张名称索引与独立空闲表](verification/XF07-v4-node.md) 升级到 `xfs/63` 请重建旧计划和索引。复跑 `test/xfs_v4_node.py` 与之前的短目录、块目录、单叶和间接映射用例。仅支持一级索引、连续数据区和一张空闲表。

[FC07a.4 按窗口查找当前已确认空闲的连续区间](verification/FC07-confirmed-ranges.md) 在专用实验机复跑 `test/xfs_v4_free_ranges.py` 和 `TestFreeRangesScale`。完整检查后才返回可查询对象，未知不作空闲，历史认领另查。下一步验证搜索窗口与正式交付核对。

[FC07a.5 限定在已确认空闲区查找文件特征](verification/FC07-free-scan.md) 用 `test/xfs_v4_free_scan.py` 核对过滤、候选与恢复原件。分别检查总读量、特征搜索读量、跳过范围和真实缺口。后续评估大量小范围读取的分配开销。

[IO01d 复用碎片卷小范围读取缓冲](verification/IO01-free-read.md) 先用 `TestFragmentedScratch` 与 `TestFreeScanShortReads` 核对计量、回调和并发，再以 `test/xfs_v4_free_io.py` 核对真实 XFS V4 合成卷。后续将工作簿检索按可验证的单元格范围实现。

[RU04a 按已知文字定位完整 XLSX 工作簿](verification/RU04-xlsx-text.md) 用 `test/workbook_xlsx.py` 和 `TestWorkbookSearch` 复现 XLSX、ZIP64、乱序部件与不一致输入的查询。下一步复用相同查询结构检查 BIFF8，再接入已交付回执。

[RU04b 在旧版 XLS 的共享字符串中查找文字](verification/RU04-biff-text.md) 用 `test/workbook_biff.py` 对照完整容器、反序扇区和短流，确认不支持的结构返回错误。后续在普通整件交付上用原计划、快照、候选编号和摘要绑定查询。

[RU04c 按原授权和交付回执离线查询工作簿](verification/RU04-workbook-receipt.md) 核对 `test/workbook_receipt.py` 的三条离线交付路径，以及 `test/workbook_tokens.py` 的文本、位置和脚本对照。后续按显式选择处理多份回执与重复内容。

[RU04d 逐份核验交付，在相同内容间复用表格检索结果](verification/RU04-workbook-batch.md) 复跑 `test/workbook_batch.py` 及可选的 `test/workbook_batch_tokens.py`。核对全部副本独立验收、不同内容单独计数和超限无部分结果。后续补齐旧版 XFS 多层目录的独立证据。

[XF07y 旧版 XFS 二级节点目录的旧名与父目录证据](verification/XF07-v4-depth.md) 升级 `xfs/64` 请重建计划和索引。复跑 `test/xfs_v4_depth.py`。仍限一张空闲表、两层索引和连续的目录逻辑空间。后续减少连续排除范围的冗余扫描检查点。

[IO01e 合并连续排除范围的扫描检查点](verification/IO01-free-batches.md) 检查 `test/xfs_v4_free_batches.py` 的新旧程序对照与旧版中间游标重开。下一步将有序分配图与原来的文件系统对象认领分开复用，保持原有导出规则。

[FC07a.6 用有序分配图预筛并保留完整文件认领](verification/FC07-ordered-files.md) 复跑 `TestOrderedFiles` 及既有六种卷的交付过滤。只有能连续覆盖查询且完整列举对象的默认扫描器才可接入。下一步验证 ext4 位图、卷尾和重开。

[FC07a.7 ext4 默认恢复与限定空闲区搜索](verification/FC07-ext4-free-scan.md) 升级 ext4/41 后重建计划与索引。复跑 `test/ext4_free_scan.py` 的 1 KiB 和 4 KiB 卷、JBD2、受限读量与条带重开。下一步核对 NTFS 簇位图及系统区域。

[FC07a.8 NTFS 空闲区搜索与系统区分配复核](verification/FC07-ntfs-free-scan.md) 升级 ntfs/18 后重建计划与索引。`test/ntfs_free_scan.py` 对照四组位图、读取上限、系统区不一致和四路条带。后续应验证大卷位图的遍历上限与内存消耗。

[IO01f 按连续范围遍历带缺口的单比特位图](verification/IO01-packed-runs.md) 复跑 `TestBitRuns` 和 `FuzzBitRuns`。每次回调位于缓存锁之外。收到错误必须丢弃前面所有结论。下一步接入 NTFS、复核剪裁和系统区交集，并单列大卷预算。

[IO01g 按连续位段查询大容量 NTFS 分配图](verification/IO01-ntfs-map.md) 升级至 ntfs/19 后重建计划与索引。复跑 `test/ntfs_large_allocation.py`，设置 `DRE_NTFS_12T=1` 可在隔离实验机复核 12 TiB 稀疏卷。下一步核对同一空间重叠的多路证据。

[FC07a.9 合并多路分配证据并保留原始冲突](verification/FC07-overlay.md) 复跑 `TestCarveOverlay` 与 `FuzzCarveOverlay`。下一步在 XFS V5 上分别核对空闲树、共享引用、反向映射及文件认领。

[FC07a.10 XFS V5 空闲区搜索与共享引用复核](verification/FC07-xfs-free-scan.md) 升级至 xfs/65 后重建计划和索引。复跑 `test/xfs_free_scan.py`，核对卷外尾部、共享块、跨组缺口和四路条带。后续继续校验按长度排序的空闲树。

[FC07a.11 XFS V5 两棵空闲树逐项核对](verification/FC07-xfs-space-trees.md) 更新 xfs/66 后重建计划和索引。复跑 `test/xfs_space_trees.py`，分别检查三层索引、缺页、计数相同而位置不同的卷。下一步处理极度碎片化的预分配文件。

[FC07a.12 保留高度碎片化 XFS 文件的逻辑零段](verification/FC07-xfs-zero-ranges.md) 升级 xfs/67 后重建计划与索引。复跑 `test/xfs_zero_ranges.py` 与 `TestXFSLogicalRuns`。超过上限且不能安全合并的文件仍可能耗尽预算。后续重点是离线定位有目录线索的候选。

[RU04e 按上级目录的部分名称找回历史版本](verification/RU04-folder-find.md) 按 `test/folder_find.py` 在镜像与输出均离线时检索目录片段。完整路径和候选名线索仍需分开核对。下一步按交付记录统计每个目录及其下级的结果。

[RU04f 离线浏览多次交付中的目录和文件数](verification/RU04-folders.md) 用 `test/folders.py` 复核离线清点。先用 `--summary` 看全批、子树和本层统计，再按名称或总字节数翻页。历史路径以外的名称线索仍须单独诊断。下一步处理缺名目录的分组查询。

[RU04g 用上级目录编号追查缺名目录下的线索](verification/RU04-diagnostic-subtree.md) 运行 `test/directory_scope.py` 和 `test/xfs_v4_catalog.py` 对照证据及父链。XFS V4 大目录的现存名称可能因报告上限整体省略，下一项核对能否保留其中能独立验证的子目录名称。

[XF07z 在超过报告容量的 XFS V4 目录中保留子目录名](verification/XF07-v4-folder-links.md) 用 `test/xfs_v4_folder_links.py` 核对两棵同名文件所在路径，交叉检查父目录的当前名称和子目录的上级编号。`xfs/68` 需重建 XFS 计划和索引。下一步核对小块卷中超过 257 条间接映射记录的目录。

[XF07z.1 从小块 XFS V4 目录的较长映射中找回上级名称](verification/XF07-v4-small-maps.md) 用 `test/xfs_v4_small_maps.py` 核对 273 条映射和四盘续跑。`xfs/69` 应重建 XFS 计划和索引。大目录有多张独立空闲表时仍需额外核对。

[XF07z.2 核对旧 XFS 大目录跨表的空闲长度记录](verification/XF07-v4-tables.md) `xfs/70` 需重建旧 XFS 计划和索引。用 `test/xfs_v4_tables.py` 复核两张物理分散的 XD2F 表、故障隔离和四盘续跑。逻辑缺页未覆盖。

[XF07z.3 核对 XFS V4 回收整页后仍在的目录记录](verification/XF07-v4-sparse.md) `xfs/71` 需重建旧 XFS 计划和索引。复跑 `test/xfs_v4_sparse.py`。区分经过映射和索引核实的目录空位与实际读错。仍不在本项中读取被释放页。

[XF07z.4 单独列出 XFS V4 缺少文件记录的旧名线索](verification/XF07-v4-untracked.md) `xfs/72` 需重建 XFS 计划和索引。运行 `test/xfs_v4_untracked.py`，普通方法和额外诊断分别核对。仅按 `--hint-state untracked` 列出弱线索，不能证明文件存在。

[RU04h 用部分原名和上级目录名查找离线目录线索](verification/RU04-diagnostic-name-search.md) 复测 `test/directory_contains.py`。`--hint-name-contains` 与 `--hint-folder-contains` 在目录诊断作业上运行。大小写敏感，不把显示替代值当成原始名称。

[RU04i 把离线目录分页固定在同一份已完成的检查点上](verification/RU04-directory-snapshot.md) 复测 `test/directory_snapshot.py`。按同一 `snapshot` 翻页，在续跑前后核对标识。仅使用可信工作目录，仍需区分缺名、孤立和未验证名称。

[RU04j 复查一条名称记录的上级目录和中断原因](verification/RU04-directory-entry.md) 复测 `test/directory_entry.py`。只在同一份 `snapshot` 下传入 `entry_refs` 的值。路径断点及元数据属于诊断，不能确认内容版本。

[RU04k 一次核对多条名称并共用上级目录证据](verification/RU04-directory-batch.md) 复测 `test/directory_batch.py`。`ancestor_indexes` 只索引当前回复。`entry.page` 仍是作业内的页编号。离线词表与系统调用复核可单独重放。

[RU04l 按单独授权采集现存目录名，保留删除线索](verification/RU04-directory-parents.md) 复测 `test/directory_parents.py`。仅支持 ext4 及两种 XFS V4 目录方法，不可与 `--include-live` 同用。无能力声明的第三方驱动拒绝计划。

[RU04m 按证据种类清点路径并定位影响最多的缺名层级](verification/RU04-directory-coverage.md) 复测 `test/directory_coverage.py`。`observed_names` 统计原始名称身份，`observations` 统计支撑它们的记录数。两者均不得当成文件恢复数量。

[IO01h 降低目录汇总、单条复查与按名称筛选的分配量](verification/IO01-directory-walk.md) 复测 `TestDirectoryWalk` 和 `test/directory_walk.py`。路径总量按完整树计算。基准统计已加载报告的单次累计分配，不含磁盘扫描。

[RU04n 逐组核对缺名和断链影响的名称](verification/RU04-directory-gaps.md) 复测 `test/directory_gaps.py` 和 `FuzzDirectoryCoverage`。缺口三项及检查点摘要必须同时给出。不能把目录页的状态当成被指记录的状态。

[RU04o 逐页查完所有路径缺口并对照删除前清单](verification/RU04-directory-gap-pages.md) 复测 `test/directory_gap_pages.py`。总数跨页不变，偏移按组计，显式偏移需同时给出摘要和页长。

[ET08w 核对 ext4 现存目录中消失的普通文件名](verification/ET08-file-history.md) 复测 `test/directory_file_history.py`。新授权绑定 `directory-files/1`。仅支持当前单块线性目录、相邻日志提交和特定普通文件。不得由名称推导导出权限。

[XF07aa 找回分两次写入日志后又被同名替换的旧文件](verification/XF07-staged-replacement.md) 升级到 `xfs/73` 后重建 XFS 计划和索引。按 `test/xfs_staged_replacement.py` 核实旧文件已释放、同名新文件仍可见。保留原有 `xaliasallocated` 回归，不能仅凭首次看到区间已占用就放行。

[XF07ab 对照同名替换前后的磁盘记录和跨版本索引](verification/XF07-replacement-evidence.md) 在隔离实验机对照 `test/xfs_replacement_evidence.py`。向 `--previous` 提供 xfs/72 的 CLI 可另查旧版计划和索引隔离，跨版本调用四次均拒绝。

[RU04p 从一条熟悉的名称查找同一处缺失的目录线索](verification/RU04-directory-gap-reference.md) 运行 `test/directory_gap_reference.py`。`--hint-gap-of INDEX` 需保存摘要，索引从零开始，不接受目录页、inode 或行号。不能用同组关系推断内容归属。

[ET08x 拆分 ext4 名称对照的失败原因并保存合成样本](verification/ET08-file-history-evidence.md) 运行 `test/directory_history_evidence.py` 和 `test/directory_file_history.py`。专用测试机上可将 `DRE_EXT4_EVIDENCE` 指向当前账户的私有目录。原 2 KiB 失败缺少镜像，不能归因为内核、样本或引擎。
