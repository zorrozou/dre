# DRE · Data Recovery Engine

DRE 是一套开发中的纯 Go 数据恢复库与命令行工具。目标是从只读镜像重组卷、提取可核验的文件和片段，并说明每个字节来自哪里。先打通可复现的小镜像恢复，再验证文件系统、盘阵和快照。

**开发状态**　请从 [当前进展与下一步](STATUS.md) 开始。文档里的计划能力不等于已有功能。未经验收的程序请只用于隔离的合成样本。

## 当前可运行的部分

[可读交付名](docs/verification/OS02-names.md) 文件系统恢复计划可加 `--portable-names`，为有依据的完整文件附加授权范围内的名称和流名。默认只用编号。输出文件名可能披露原始名称。

[Linux 只读设备](docs/verification/OS01-source.md) 使用 `--device` 明确选择离线整盘或分区。测试入口仅验证过隔离环境中的临时 loop 映射。

已完成 [MD 直接成员](docs/verification/MP01-md-direct.md)、MD 整盘分区或常规 LVM2 检查时，可先用 [`dre compose --plan … --list`](docs/verification/RU03-storage-choices.md) 只读列出阵列与逻辑卷，核对目标身份和快照来源。生成的存储配置另行进入计划和授权。

[LVM2 卷组检查](docs/LVM.md) 通过 `--inspect-lvm` 区分物理卷、版本、提交与预提交记录。加 [`--member-partitions`](docs/verification/MP01-lvm-partitions.md) 可在完整分区内查找物理卷。可选择搜索历史文本或核对独立备份。用 [`dre compose --plan … --vg-digest … --lv …`](docs/verification/MP01-lvm-compose.md) 按已提交的记录选择目标卷。`kind: lvm2` 视图可读取线性、多段与条带逻辑卷，也能分别提取原卷、传统快照、精简卷及精简快照。精简池支持 v2 静态映射和外部原卷。

[Linux MD 成员检查](docs/MD.md) 通过 `--inspect-md` 检查常规位置的 0.90 小端与 1.x 超级块、事件、槽位、冲突和排除项。加 [`--member-partitions`](docs/verification/MP01-md-partitions.md) 可定位整盘上的成员分区。此模式只报告元数据。核对后可通过 [`dre compose --plan … --array …`](docs/verification/MP01-md-compose.md) 生成独立的阵列配置，供下一步计划使用。对符合条件的单个降级阵列可[逐个确认缺失槽位](docs/verification/MP01-md-missing.md)。另可用 `kind: md` 视图只读组合 RAID0、RAID1、RAID5、RAID6 和 RAID10，按区间报告重建、缺失与冲突。

[多来源视图](docs/STORAGE.md) 使用 `--storage graph.json` 一次绑定成员文件、范围与缺口。已支持已知参数的切片、顺序拼接和等宽条带，可继续读取分区、文件系统和格式。

[闪存采集](docs/NAND.md)、[UBI 卷](docs/UBI.md)和[QCOW2 父子镜像](docs/QCOW2.md)分别在卷图构建读取视图。[JFFS2](docs/verification/FS-jffs2.md)、[EROFS](docs/verification/ER-erofs.md)、[SquashFS](docs/verification/SQ-squashfs.md) 和 [CramFS](docs/verification/CR-cramfs.md) 的已支持变体和内容范围见各自验证记录。

[Linux ROMFS](docs/verification/RO-romfs.md) 用 `--driver romfs --find-volumes` 查找镜像，`--include-live` 提取可达普通文件。可识别硬链接，不按扩展名猜测内容。

[UDF](docs/verification/UD-udf.md) 用 `--driver udf --include-live` 提取闭卷上的普通文件。已测单物理分区、嵌入、短长分配描述符、空洞和主备选择。未实现虚拟分区或备用表。

[ISO 9660](docs/verification/FS-iso9660.md) 用 `--driver iso9660 --include-live` 提取卷内文件。默认读主目录，可显式选择 `--method joliet` 或 `--method rock-ridge`。`--driver iso` 则交付整个镜像。

[ELF](docs/verification/M3-elf.md) 用 `--driver elf`，按最后被引用的文件字节划界，支持两种字节序和无节表程序。

[Windows PE](docs/verification/M3-pe.md) 用 `--driver pe`，保留文件内可核对的调试数据、符号表、字符串表和属性证书表。

[八组文件雕刻对照](docs/verification/M3-boundaries.md) 给出同镜像原件、共用扫描、内嵌和未交付的证据。可用 `dre capabilities --details` 查询可选驱动。

[归档](docs/verification/M3-records.md) 可用 `--driver tar --driver cpio --driver ar` 找回连续的多成员归档。只保存原始字节，不把成员名当作本地路径。中间损坏时，`--allow-partial` 可另存损坏处之前完整记录覆盖的范围。后续能独立读通的记录仍保留。

[7z 和 RAR](docs/verification/M3-containers.md) 使用 `--driver 7z --driver rar`。识别连续单卷的实际边界，输出保留原始归档。压缩成员内容需要另行核对。

[SquashFS XZ](docs/verification/SQ-xz.md) 提取压缩卷上的可达文件，分别检查目录、正文块与共享尾片。驱动已升至版本 5，先重建旧计划与索引。

[XZ 和 LZMA](docs/verification/M3-xz.md) 用 `--driver xz` 或 `--driver lzma` 定位单条压缩流。XZ 核对每块、索引和文件尾。LZMA 只能证明解码结构。

[压缩流](docs/verification/M3-packed.md) 可用 `--driver zlib --driver bzip2 --driver gzip --driver zstd --driver lz4 --driver lzop` 逐个找回相邻压缩件。输出保留压缩字节。Zstandard 和 LZ4 未带整帧内容校验时仅标记结构可读。lzop 的逐块校验也单独列明。使用 `--check-stream` 还可以在已选文件的逻辑内容上单独验证。

[Java 类文件](docs/verification/M3-class.md) 用 `--driver class`。按常量、成员与属性表确定边界，不加载或执行文件。

[Mach-O](docs/verification/M3-macho.md) 用 `--driver macho`。单架构与通用文件一同保留，只想交付完整外层可加 `--outer-only`。

[EMF 绘图恢复](docs/verification/FC03-emf.md) 用 `--driver emf`。检查记录数和边界。非标准的两个结束字段写法会有单独标记，图形内容需要独立核对。

[复合文档恢复](docs/verification/FC03-cfb.md) 用 `--driver cfb`。先检查扇区分配、目录和各条流能否相互印证。只能确认容器时，不推断文件扩展名。 新版会继续检查 [BIFF8 工作簿](docs/verification/FC03-biff.md)的表位置、行列和文本引用。旧版 CFB 计划及索引需要重建。

[PDF 版本恢复](docs/verification/M3-pdf.md) 用 `--driver pdf`。默认保留有引用关系的历史版本，`--outer-only` 只交付最外层的完整范围。正文和页面完整性需另验。

[ZIP 与 ZIP64](docs/verification/M3-zip.md) 用 `--driver zip`，按目录反推整个包的范围。STORE 和 DEFLATE 在预算内复核每个成员的 CRC。只交付原始归档。

[批量工作簿检索](docs/verification/RU04-workbook-batch.md)使用 `dre workbook-batch` 逐份复核 1 至 64 件交付，相同内容只解析一次。支持按全部候选编号回查，不能判断的组单列。

[离线工作簿检索](docs/verification/RU04-workbook-receipt.md) 通过 `dre workbook-find` 选择已完成任务中的一份整件回执。原盘可离线。查询词从标准输入读取，先核对文件摘要，再返回有限的命中位置。

[工作簿文字定位](docs/verification/RU04-xlsx-text.md) 通过 `filecheck.SearchWorkbook` 查询已获授权的完整 XLSX 和 [BIFF8 XLS](docs/verification/RU04-biff-text.md)。默认只返回位置、数量和整件摘要，不输出原文或公式。

[XLSX 结构检查](docs/verification/FC03-xlsx.md) 与 `--driver zip` 共用一次展开。只有包关系、工作表和文本下标等也吻合时，才额外标注表格类型。升级 `zip/2` 后重建旧 ZIP 计划及索引。

如果 ZIP 末尾丢失，单独选择 `--driver zip-entry` 查找[有可核验长度和校验值的成员](docs/verification/FC03-zip-entry.md)。[流式 DEFLATE](docs/verification/FC03-zip-stream.md) 也可在尾部复核长度。输出保留本地头、原有内容和存在的描述符，可能仍是压缩数据。原名和目录未知。两种驱动并用时可加 `--outer-only` 优先保留完整归档。

[RPM 软件包](docs/verification/FC07-rpm.md) 用 `--driver rpm`，只核包头与存储正文摘要，不安装或执行内容。

[PostgreSQL 堆页](docs/verification/FC07-pgheap.md) 用 `--driver pgheap`，每次确定单页，表归属和行可见性另需证据。

[PostgreSQL 预写日志段](docs/verification/FC07-pgwal.md) 用 `--driver pgwal`，按段内记录的 CRC32C 和跨段依据分级。

[文本片段](docs/verification/FC06-blocks.md) 用 `--driver text`。显式加 `--allow-partial` 后才导出 `.part`，保留原始字节和填充。`--check-stream text` 只在已选择的逻辑文件中观察。

[InnoDB 独立表空间](docs/verification/FC07-innodb.md) 用 `--driver innodb`，核对空间标识、分配位和逐页校验。

[Elasticsearch 日志](docs/verification/FC06-translog.md) 用 `--driver translog` 识别已验证的连续操作。只按片段交付。[旧分块线索](docs/verification/FC06-hint.md) 需单独选择 `--driver translog-hint`，不能据此断言日志有效。

[MySQL 二进制日志](docs/verification/M3-binlog.md) 用 `--driver binlog`。按完整事件边界和校验范围分级，使用中的日志只提取片段。

[MP3 连续帧](docs/verification/M3-mp3.md) 用 `--driver mp3`。带校验的帧也只确认结构。长文件若每帧都可独立开头，需按标记数量设置 `--max-candidates`。

[MP4、MOV、M4A 和 3GP](docs/verification/M3-mp4.md) 用 `--driver mp4`。核对本地样本、媒体区和分段位置，按原始容器字节交付。

[Matroska 与 WebM](docs/verification/M3-mkv.md) 用 `--driver mkv` 按分段、轨道与媒体块定界。没有明确分段终点时最多交付已定位的片段。

[FLV 文件](docs/verification/M3-flv.md) 用 `--driver flv`。核对标签尺寸与可用的元数据长度，只有容器证据时标为结构匹配。

[Ogg 页与交错流](docs/verification/M3-ogg.md) 用 `--driver ogg`。逐页核对 CRC 和所有流的结束标志，缺失尾部时可选保留已核对的整页。

[TIFF 与 BigTIFF](docs/verification/M3-tiff.md) 用 `--driver tiff`。依据多页目录、条带和图块确定范围，另选 `jpeg` 可提取独立的缩略图。

[图片雕刻](docs/verification/M3-images.md) 用 `--driver jpeg --driver png --driver gif`。支持按完整结构判断结束位置，另外逐块校验 PNG。需要嵌入图片时保留默认交付方式。

[按内部长度雕刻](docs/verification/M3-lengths.md) 可显式选择 `--driver bmp`、`webp`、`wav`、`sqlite` 与 `iso`，多项重复写 `--driver`。`structured` 表示整个区间可读且格式边界相符，正文完整性仍需验证。默认只选择 `lucene` 和 `gzip`。

[雕刻内嵌件](docs/verification/M2-carving.md) 默认保留各个通过校验的结果。`--outer-only` 只将可交付外层内的完整雕刻件改为仅报告，保留内嵌位置和证据。

[只交付空闲区的雕刻结果](docs/verification/FC07-free.md) 在文件系统和雕刻联合计划上加 `--free-carves-only`。默认扫描仍覆盖授权范围。[ext4](docs/verification/FC07-ext4-free-scan.md)、[NTFS](docs/verification/FC07-ntfs-free-scan.md)、[XFS V5](docs/verification/FC07-xfs-free-scan.md) 的默认扫描和旧版 XFS 的 `v4-free` 方法可加 [`--scan-confirmed-free`](docs/verification/FC07-free-scan.md)，只在确认空闲的范围查找支持的文件特征。只有当前空闲且没有文件认领的区间才允许单独雕刻交付。[旧版 XFS 仅雕刻](docs/verification/FC07-v4-free.md)可在满足完整归属和日志条件时显式使用 `--driver xfs --method v4-free --driver pdf --free-carves-only`。分配区间很多时按[顺序核对](docs/verification/FC07-carve-partition.md)，历史认领单独检查。

[联合验收](docs/verification/M2-joint.md) 以 `--driver xfs --driver lucene` 为例。两条路径对同一段完整源字节独立判定，符合条件时保留两份证据并共用交付。格式冲突会在摘要中标出。

[分区与找卷](docs/verification/M2-partition.md) 支持 `--layout` 只查表，`--find-volumes` 搜索无表卷，或 `--partition 1` 只在第一个分区恢复。GPT 主备冲突时保留两份记录并停止自动选择。

[OverlayFS 目录合并](docs/OVERLAY.md) 可用 `--driver overlay --include-live` 读取已知层和目录，分别保留属性来源和正文来源。已测带元数据校验的 ext4 后端、已确认挂载规则的目录改名（`redirect_dir`）以及独立的 OCI 未压缩 tar 变更层。

重格式化后可用 `--driver ext4 --probe-backups` [分别列出主卷头和不同卷的备份位置](docs/BACKUPS.md)，无需输出目录。已核实旧 UUID 和现卷类型时，用 [`prior-journal` 或显式 `prior-unmount`](docs/verification/M3-prior-journal.md) 检查删除前后的内联原文。若文件在删除后仍被进程持有，可用 [`prior-orphan`](docs/verification/M3-prior-orphan.md) 核对旧名单。它会保留新卷占用和后来释放的证据，允许按原始逻辑位置提取未冲突的片段。

旧名单或 inode 表已被新卷覆盖时，[`prior-orphan-log`](docs/verification/M3-orphan-log.md) 仅使用最新一笔完整提交里的旧元数据。可提供 `--expect-extent-sha256` 确认一个目标，或用 `--allow-partial` 导出待核验的已知区间。

旧日志最后一笔缺提交块时，[`prior-orphan-home`](docs/verification/M3-orphan-home.md) 可在新 ext4 的初始分配可核实时检查原位置。未提交记录只用于排除矛盾，非空对象仅按片段交付。

[ext4 主超级块失效](docs/verification/M3-ext-backup.md)时用 `--driver ext4 --method backup` 检查独立备份、根目录和内部日志。主组描述符表也有损坏时，另用 `--driver ext4 --method backup-gdt` 在内存中核对副本和已提交的日志页。两种方法都只读源卷。

[ext4 外部日志](docs/verification/M3-extjournal.md) 用 `--storage pair.json --driver ext4 --method journal` 读取主卷和单独的日志卷。支持三种块大小的正常卸载样本。外置日志尚不处理异常关机后的回放。

[ext4 异常关机](docs/verification/M3-active.md) 用 `--driver ext4 --method replay` 只读检查内部 JBD2 的已提交记录，找回删除、截断前和名单中的文件。`replay-empty` 单独核对空件。不会挂载或修改源卷。先用 [`--method replay-points --list-only`](docs/verification/JB02-replay-catalog.md) 查询可选提交。若只需要截至某次提交的结果，可选 [`--method replay-journal --replay-at 序号`](docs/verification/JB02-ext4-point.md)。指定时点只交付可由日志核对的正文与原生零。[外置活动日志](docs/verification/ET05-external-replay.md)先核对两盘共同状态，支持按提交恢复。相邻文件随后变化时，仍可[逐槽追溯截断前正文](docs/verification/ET05-per-inode.md)。`ext4/35` 在按目录取回文件前核实[索引根](docs/verification/ET08-index-root.md)及[中间页](docs/verification/ET08-index-nodes.md)。索引无法核实时，仍可按独立文件编号选择。升级后重建 ext4 计划及索引。

旧 ext4 压缩日志的正文分散时，可用 [`raw-gzip-tree` 或 `raw-gzip-leaves`](docs/verification/ET07-gzip.md)找回通过校验的首个 GZIP 成员。只保留原压缩字节，路径及版本未知。 分散的 [ZIP 归档](docs/verification/ET07-zip.md)另用 `raw-zip-tree` 或 `raw-zip-leaves`，有多个可能的结尾时需要原件摘要。

[ext4 快速提交](docs/verification/M3-fast-commit.md) 用 `--driver ext4 --method fast-commit` 核对根目录中文件的创建、改写、硬链接和最后删除。支持普通提交已有文件的追加、打洞、截断与部分树变化。日志能证明映射，外部数据块内容仍须原件摘要另验。

[F2FS 常规文件](docs/verification/FS-f2fs.md) 用 `--driver f2fs --include-live` 读取单设备 4 KiB 镜像，按检查点核对地址和段归属。可用 `--list-only` 仅检查映射。尚未恢复删除和异常关机历史。

[Btrfs 接入实验](docs/verification/BT-btrfs.md) 通过 `--driver btrfs --include-live` 访问已提交文件和子卷。单至四成员 RAID0、RAID1、RAID10、RAID1C3 和 RAID1C4 的分组恢复、内核快照、zlib、LZO 和 Zstandard 压缩切片已实测。支持 CRC32C、XXH64 和 SHA-256 校验。当前不搜索已释放的历史树。用 `--directory` 限制可交付路径。

[HFS+ 与 HFSX](docs/verification/HF-hfsplus.md) 使用 `--driver hfsplus --include-live`。按目录和反向记录核实名字，分开读取数据叉与资源叉。当前只验正常卸载且无日志、无非空扩展属性树的卷。

[指定 ext4 记录](docs/verification/ET08-inodes.md) 用 `--inspect-geometry` 查看卷布局，或用 `--inspect-inode 14` 逐项核对分配和校验。默认不读在用记录的字段，不导出正文。

[ext4 记录详情](docs/verification/ET08-inode-details.md) 在编号检查时显式加 `--inode-details` 才报告 UID、GID、创建时间与块计量。

只有主卷头与单条记录时，可用 [ext4-record](docs/verification/ET08-detached.md) 离线检查字段。位置与分配状态仍待核实。 没有卷头时使用[单记录模式](docs/verification/ET08-raw-linux.md)，单独保留假设。

[ext4 映射根](docs/verification/ET08-extent-slots.md)与[传统块指针](docs/verification/ET08-pointers.md)共用 `--inode-map`，只解释指定编号中的映射项。按声明和残留分列，不能当作内容恢复凭据。

[XFS V4 目录证据](docs/verification/XF07-v4-slots.md)用 `--driver xfs --method v4-owners --inspect-directories`。日志不可读时也能独立查找旧名，支持短目录、单块和[单叶索引的多页目录](docs/verification/XF07-v4-leaf-directory.md)，包括[间接映射](docs/verification/XF07-v4-map-leaf.md)。更大的目录可查[一级节点和多叶索引](docs/verification/XF07-v4-node.md)、[二级索引](docs/verification/XF07-v4-depth.md)和[跨表目录](docs/verification/XF07-v4-tables.md)。批量删除后可[核对内部空位两侧的目录页](docs/verification/XF07-v4-sparse.md)。现存名称超出报告容量时，可[单独核对子目录名](docs/verification/XF07-v4-folder-links.md)。类型未知和编号残缺会单独标明。若需要查[编号已经不在索引中的名称](docs/verification/XF07-v4-untracked.md)，使用单独的 `--method v4-released-names`。查询不交付文件。

[ext4 目录证据](docs/verification/ET08-directories.md) 用 `--driver ext4 --inspect-directories` 单独核对目录页、残留文件名和父子关系。`query --directory-tree` 支持[在删除线索之外只采集现存目录名](docs/verification/RU04-directory-parents.md)、[按原名、父子编号或证据离线筛选](docs/verification/RU03-directory-hints.md)，也可[按上级和文件名片段查找](docs/verification/RU04-diagnostic-name-search.md)、[固定分页检查点](docs/verification/RU04-directory-snapshot.md)、[复查单条名称的父链](docs/verification/RU04-directory-entry.md)、[批量核对多条线索](docs/verification/RU04-directory-batch.md)或[按证据清点路径缺口](docs/verification/RU04-directory-coverage.md)，不能凭目录观察结果导出文件。

[其他提交之间的目录关系](docs/verification/ET08-intervals.md) 历史算法第 3 版逐笔核对中间最多 16 次提交。日志缺口仍不允许补名。

[连续删除后的目录名](docs/verification/ET08-sequence.md) 历史算法第 2 版可向前核对连续的多次删除。后面出现过相同编号或相同名字时保留代号。

[多页索引下的旧名](docs/verification/ET08-index-history.md) 支持根直接连接叶页、近期保有完整日志副本的情况。可核实[最多 16 次空提交](docs/verification/ET08-index-empty.md)。第 6 版另支持[根与叶之间有一层中间页](docs/verification/ET08-index-branches.md)。升级后重新生成目录历史计划。

[用日志核对旧目录名](docs/verification/ET08-history.md) 在目录检查计划中加 `--directory-history`，可用两次相邻提交核对已删除目录的旧名。没有足够证据时保留代号。

[跨文件系统占用查询](docs/ALLOCATION.md) 使用 `--driver ext4 --inspect-allocation 4096:8192` 查卷内一段空间。需要先了解空间分布时，加 [`--allocation-bins 16`](docs/verification/IX02-allocation-profile.md) 汇总当前占用、空闲、未知、冲突和最长连续空闲位置。完成后用 [`query --allocation-brief`](docs/verification/IX02-allocation-brief.md) 查已存统计，可加 `--limit 3` 看空闲字节最多的三个区间。可选 ext4、XFS、NTFS、FAT、exFAT 和 HFS+ 系列，返回当前占用、空闲、未知、冲突及依据，不交付文件。加 `--allocation-history` 可查询 ext4 与 XFS 的保留事务，以及 FAT32、exFAT 和 NTFS 已删除记录指向的位置。

[纯雕刻复用](docs/verification/FC09-index.md) 可在首次报告或交付时保存标记。同一份镜像之后根据原件摘要选图时，省去重复定位。仍须核验完整来源和候选文件。

[混合索引](docs/verification/FC09-mixed-index.md) 支持文件系统和文件雕刻一起运行。可在正常交付或只出报告时加 `--save-index`，后续复用标记，重新确认文件及分配状态。使用 `--from-index KEY --candidate ID` 从[纯雕刻或混合索引中点选交付](docs/verification/FC09-index-selection.md)。

[复用索引](docs/INDEX.md) 可在常规文件系统恢复时加 `--save-index`。后续计划用 `--from-index KEY`，继续独立检查来源、正文和交付范围。单独建索引与顺便保存的读量见实测表。

[核对输入成员](docs/MEMBER_CHECKS.md) 可以在计划里加 `--member-sha256 ID=HEX`，先核实主卷或独立附件与采集摘要一致。没有外部清单时可以省略。若掌握各物理窗口的采集摘要，可用 [`--verify-capture`](docs/verification/MP01-capture.md) 在重组前核对，额外读取所有在场成员的声明窗口。

[先列候选和按版本恢复](docs/SELECTION.md) 用 `plan --list-only` 生成文件系统清单，无需输出目录。恢复时用 `--object` 选没有歧义的对象，用 `--candidate` 明确指定一个或多个版本及数据流。已有原件摘要时可用 `--match-sha256` 将交付限制为内容匹配的完整文件或流。若还知道原 ext4 文件的 inode、代次和字节数，使用 [`--expect-extent-sha256`](docs/verification/M3-extent-digest.md) 核对原位置与已提交的旧日志副本。

[按逻辑文件校验](docs/STREAMS.md) 可用 `--check-stream FORMAT` 检查碎片重组、解压或多成员读取后的文件内容。沿用裸盘格式规则，保留文件内相对位置，交付范围仍由恢复计划决定。

[Lucene 编码与索引](docs/verification/M3-lucene.md) 给出 123 项精确名称、35 种后缀及 88 和 91 份原件对照。格式版本、名称证据和文件校验分别报告。

[ext4 已分配索引页](docs/verification/CP01-allocated.md) 可用 `--scan-allocated` 交叉核对日志和历史页，仅交付仍允许读取的空闲片段。

[ext4 重复映射](docs/verification/CP01-repeated.md) 在深度扫描中可用 `--no-dedup` 分开列出同一映射的残页。可读片段仍须明确授权。

[裁零副本](docs/verification/CP01-trim.md) 用 `--trim` 额外保存去掉首尾零的副本。原件、内部零和缺口边界保持，副本有单独的回执和写入统计。

[两类校验窗口](docs/verification/FC09-window.md) 可分别限制压缩流和依靠尾部定界的格式，默认沿用各格式原有校验范围。

[单件输出上限](docs/verification/FC09-prefix.md) 可用 `--max-file-blocks N` 取每个候选的开头。发生截短只允许以片段交付，需启用 `--allow-partial`。

[证据等级和签名参考分](docs/verification/FC09-thresholds.md) 使用 `--min-grade verified` 筛选通过校验的雕刻候选。需要查看历史签名参考分可显式指定 `--min-conf 0`。

[并发签名匹配](docs/verification/FC09-parallel.md) 可在同时搜索多种格式时设置 `--scan-workers 4`。默认串行，单独设置这个选项只并行匹配。

[连续两份镜像](docs/verification/JB02-index-refresh.md) 可先用 `--save-index --track-batches` 记录分段依据，换镜像后用 `--refresh-index KEY` 只重扫变化区域的签名。可加 `--scan-with-hash` [同时完成签名搜索和来源指纹读取](docs/verification/JB02-stream-refresh.md)。完整核验来源和候选文件仍然保留。

[分片读取](docs/verification/FC02-shards.md) 在独立签名雕刻中可用 `--scan-shards 4` 并行读取同一批次的四段。最多 8 路，按原位置归并。含块分类、累计读取预算或扫描时限的任务仍按序读。

[按来源限速](docs/verification/RU02-source-rate.md) 用 `--source-read-bps N` 限制每个来源每秒申请的字节数，对慢成员可用 `--member-read-bps ID=N` 单独收紧。

[限时扫描和续跑](docs/verification/FC09-time.md) 可用 `--max-scan-seconds S` 限制单次雕刻的查找和校验时间。超时后先查 `query --stats`，核对未扫描字节、命中文件头和已核验数量。

[块范围和大小筛选](docs/verification/FC09-selection.md) 在单独雕刻时用 `--scan-block N` 或 `--scan-from N --scan-to M` 选择文件起点，用 `--min-size`、`--max-size` 限制候选长度。授权边界仍用 `--read`。

[自定义文件规则](docs/verification/FC05-rules.md) 用 `--rule 规则.json` 在原始视图中找候选，`--stream-rule 规则.json` 只核对文件内部记录。提供四份 JSON 示例。最高按片段分级，需要 `--allow-partial` 才输出。

[仅报告模式](docs/verification/FC09-preview.md) 用 `dre plan --source IMAGE --work DIR --driver NAME --report-only` 验证内容、记录证据并估算可交付量，省略输出目录。正常直接恢复仍可一次批准。

[精简版本查询](docs/verification/RU03-brief.md) 用 `dre versions --work DIR --job PLAN_ID --contains ledger --suffix .csv --ignore-case --brief` 先查候选、路径、流及交付状态，按需再核对完整证据。

[重复任务实测](docs/verification/BM03-reuse.md) 对照已有专用脚本与 DRE，分别记录首次处理、追加摘要和中断续跑的交付质量、读取量、命令耗时及返回文本。

[大批量离线索引](docs/verification/RU03-catalog.md) 用 `dre catalog --build --work DIR --job ID --max-write N` 从历史交付建立索引。按摘要定位所有整件副本。查询只需索引和先前保存的编号。

[按目录浏览交付](docs/verification/RU04-folders.md) 用 `dre folders --work DIR --job ID1 --job ID2 --by-size` 查每个目录已交付的整件。硬链接在同一统计范围内只算一件，附带确认名称数。

[按内容清点交付](docs/verification/RU03-inventory.md) 用 `dre inventory --work DIR --job ID1 --job ID2 --summary` 分别统计普通回执、整件、不同内容、确认名称、同名冲突与原件摘要匹配。分页可用 `--duplicates-only`。当前实物另用 `dre verify` 复读。

[给出摘要后查历史交付](docs/verification/RU03-receipt.md) 用 `dre query --work DIR --job PLAN_ID --receipt-sha256 HEX`。可以断开源盘与输出盘，查当时交付的整件、片段和假设。回执只反映提交时的内容。

[只看已选候选](docs/verification/RU03-selected.md) 用 `dre query --work DIR --job PLAN_ID --jsonl --selected-only` 查点选后各件是否交付。也会列出选中但未写出的对象。

[只读统计和候选分页](docs/verification/FC09-query.md) 用 `dre query --work DIR --job PLAN_ID --stats` 区分候选、已交付对象、片段回执和原始块，再用 `--jsonl --grade partial --limit 5` 查看一页。末行 end 表示本页完整，作业是否结束看 finished。

[交付对比](docs/COMPARE.md) 用 `dre query --work DIR --job NEW_ID --compare OLD_ID` 核对补盘后新增的文件范围、整件和仍无法判断的重叠内容。只读取已保存记录。

[目录查询](docs/TREE.md) 用 `dre query --work DIR --job PLAN_ID --tree` 只看一层。`--directory 相对路径` 进入目录，`--unplaced` 单独列出无法确认的名字、无名对象和雕刻结果。可分页，复用已保存作业。每条候选的 `original_sha256_result` 单列与指定原件摘要的核对结果，交付文件复读另看回执。

[原名和目录范围](docs/NAMES.md) 将磁盘字节与显示路径分开。标签可能恰好等于另一个文件的真名。需要判断目录关系时，查 `file.links[].proven`、可见性和依据，不能单凭显示名判断。

[FAT 系列实验](docs/verification/FS-fat.md) 通过 `--driver fat` 处理 FAT12、16、32 和 VFAT。删除后簇链断开时，保留首簇和不确定的后续位置。猜测区间不计入恢复成功。`--driver exfat` 使用 exFAT 目录项组、分配位图与有效长度。在删除记录明确指出连续位置时，可以绕过失效的链，分别核验每一簇。

[孤立 extent 页](docs/verification/M3-fragments.md) 用 `--driver ext4 --method aggressive` 扫描。若希望输出已知部分，加 `--allow-partial`。可与其他方法合用，无法确定 EOF 的对象始终只算残片。

[删除名字后继续写入的内联文件](docs/verification/ET03-open-inline.md) 逐次核对已提交的更改，交付关闭前能证实的最后一个值。对于[普通数据块](docs/verification/ET03-open-data.md)，逐笔核对扩展、缩短和释放记录。[多段写入](docs/verification/ET03-open-fragments.md)可跨块组核对。单块正文带后续撤销记录且满足额外条件时，只凭已知原件的 `--match-sha256` 完整匹配交付。[稀疏写入](docs/verification/ET03-open-sparse.md)将已证实的内部空洞与后来丢失的块分别处理。[首尾稀疏区](docs/verification/ET03-open-boundaries.md)要求文件长度和已写区段保持稳定。[固定未写预留区](docs/verification/ET03-open-unwritten.md)保留逻辑零，实际写入过的区域缺失时保留缺口。[预留区转为正文](docs/verification/ET03-filled-reservations.md)要求整段原处写入并有后续独立确认。[只写入其中一部分](docs/verification/ET03-partial-reservation.md)时，保留其余未写范围的逻辑零。[分两次写入](docs/verification/ET03-staged-reservation.md)时，要求每次的映射都由后续独立版本确认。[根指向一个外部索引页](docs/verification/ET03-open-leaf.md)时也能核对部分写入及关闭顺序。正常卸载的[内部日志局部缺读](docs/verification/ET04-retained.md)时，仍可使用从日志头向前连续核实的提交。对[分散在多张叶页的文件](docs/verification/ET03-open-leaves.md)，支持稳定的一级或二级索引。升级到 `ext4/40` 后重建计划及索引。

[双重和三重间接块](docs/verification/ET03-levels.md) 同一笔提交核对整棵索引树，区分新增正文和有证据的稀疏区间。

[传统单重间接页](docs/verification/ET03-indirect.md) 同笔校验更早的文件记录与索引，保留证据不足时的直接块前缀。

[最后一次关闭后](docs/verification/ET03-closed.md) ext4 日志方法核对文件从仍在占用到最终释放的过程。旧计划和索引需重新生成。

[打开后删除](docs/verification/ET03-held.md) 对照 ext4 四种方法能找回的文件、缺失片段和占用冲突。

[ext4 已删除但仍被打开的文件](docs/verification/M3-orphan.md)可用 `--driver ext4 --method orphan`，也可重复指定 `--method` 与 `journal`、`normal` 合用。仅处理不需要回放的离线来源。

XFS 整组释放后，`--method released --allow-partial` 可显式提取有日志证据的[实时区](docs/verification/XF06-released.md)或[普通数据区](docs/verification/XF06-data-release.md)历史片段。需要同时保留普通路径时再加 `--method standard`。[多段文件](docs/verification/XF06-fragmented-release.md)可配合 `--join-fragments` 按连续逻辑范围输出。[共享空间检查](docs/verification/XF03-refcount.md)区分共享块、已占用块和分配冲突。[反向映射查询](docs/verification/XF03-reverse.md)列出各个物理区间上当前的文件编号和逻辑位置。[导出前核查归属](docs/verification/XF03-owners.md)只保留无冲突区间。[共享次数](docs/verification/XF03-sharing.md)按实际映射位置交叉核对。如需单独提取普通文件内的[用户属性](docs/verification/XF03-attributes.md)，使用 `--driver xfs --include-live --method user-xattr`。也支持[单叶与跨块属性](docs/verification/XF03-attrleaf.md)。提取[符号链接目标](docs/verification/XF03-links.md)使用 `--driver xfs --include-live --method link-target`，只写普通文件。对已退出索引的 XFS 旧槽用 `--method physical-inodes` 核对[物理副本](docs/verification/XF04-physical.md)。历史片段写出时需 `--allow-partial`。整组释放后的[分步分配](docs/verification/XF06-staged.md)仍使用 `--method released`，只交付有写入与释放依据的历史片段。日志地址不可用时，`--method physical-search` 可在[空闲区查找旧槽](docs/verification/XF04-search.md)，可同时选择 `residue` 或 `residue-trim`。文件仍在但被截短时，单独使用 `--method before-truncate --allow-partial` 查找[已释放的历史区间](docs/verification/XF05-truncate.md)。同名位置出现不同版本时可查看[旧名变更线索](docs/verification/XF07-aliases.md)。[单块目录](docs/verification/XF07-block-aliases.md)也可查询有历史记录的旧名。[分次预留的历史文件](docs/verification/XF06-reservations.md)逐段核对分配、实际写入和释放。[改名并分次解除链接](docs/verification/XF07-held-aliases.md)时，核对旧名变更和释放记录。在已验证的 XFS V5 短目录和单块目录中，若[最后两个硬链接依次删除或旧文件被同名替换](docs/verification/XF07-final-names.md)，可用目录和映射历史交叉核对，旧名仍只作线索。[重复提交空状态](docs/verification/XF07-clear-history.md)也需要核对每一条记录。[整组注销延后完成](docs/verification/XF06-deferred-chunk.md)时，需要成对记录和实际空闲区变化同时成立。[两页目录的历史名](docs/verification/XF07-leaf-history.md)仅作线索。文件槽清空时还需独立核对改名、硬链接或同名替换、正文位置及释放。当[一笔提交中同时出现两项释放任务](docs/verification/XF06-shared-completion.md)时，分别验证各自配对和空闲空间变化。升级到 `xfs/34` 后重建计划和索引。

[跨记录日志](docs/verification/XF06-spanning.md) `xfs/12` 在 v5 主卷头和内置日志下支持完整连续的跨记录提交。旧 XFS 计划和索引需重建。

[XFS 共享文件分步删除](docs/verification/XF03-shared-retirement.md) 仅在日志、残留映射、当前空闲区和保留克隆吻合时恢复两端。中间仍被占用的范围保留为缺口。[短目录或单块目录扩展](docs/verification/XF07-leaf-growth.md)后，也能核实改名、最后解绑和同名替换时的历史版本。启用了[区间交换](docs/verification/XF07-exchange.md)的已验证布局可用 `--method current --include-live` 提取干净卸载后的现存文件。解除链接后[重复出现的空记录](docs/verification/XF03-empty-checkpoints.md)逐条核对，不能代替原始文件大小。[稀疏文件](docs/verification/XF03-sparse-retirement.md)分别记录可证实的逻辑空洞、实际数据及不可读区间。[高度碎片化文件](docs/verification/FC07-xfs-zero-ranges.md)超出映射上限时可以合并相邻的已知零区间。[待修复的卷](docs/verification/XF03-repair.md)保留能单独核对的正文，路径只作提示。[父目录指针](docs/verification/XF07-parent.md)可在支持的布局下反向核对现存路径。另支持[独立属性页](docs/verification/XF07-parent-trees.md)内的父指针。两种布局都可单独选择[用户属性或链接目标](docs/verification/XF07-parent-streams.md)。[多记录事务](docs/verification/XF07-frame-tail.md)支持两个完整操作间尾部恰余 12 字节的情况。多叶目录下的文件在解除链接后若槽位被清空，可用[三次链表状态](docs/verification/XF07-unlinked-buckets.md)独立核查旧映射。主头已清零或不可读、卷长已知且所有次级组头完好时，可用 [`v4-secondary`](docs/verification/XF06-v4-secondary.md) 减少列举读量。仅取得卷前段时可试 [`v4-truncated`](docs/verification/XF06-v4-truncated.md)。未取得的尾部仍是缺口。升级到 `xfs/64` 需重建旧计划和索引。

[XFS 实时区删除](docs/verification/XF06-rt-retirement.md) 核对分步释放记录与删除前的完整映射。

[相邻片段合并](docs/verification/CP02-join.md) 用 `--allow-partial --join-fragments` 减少分散的输出文件，保留每一处缺口。

[分段主文件表](docs/verification/NT05-linked.md) 在主副记录和两份位图支持的布局下接续 NTFS 系统表。ntfs/8 起另支持[跨簇外置属性列表](docs/verification/NT05-external.md)。`ntfs/11` 可处理[记录位图位于扩展记录或跨两条记录](docs/verification/NT05-record-bitmap.md)的布局。文件名受损时，可查看[目录记录中的名称线索](docs/verification/NT03-resident-index.md)。大目录可另加 `--method directory-index` 核对[外置索引页](docs/verification/NT03-directory-pages.md)。卷根目录可单独加 `--method root-index` 核对[根目录页](docs/verification/NT03-root-index.md)。这些线索不用于目录授权。[主文件表和记录位图共用扩展记录](docs/verification/NT05-packed-records.md)时逐项核对。[卷位图分段](docs/verification/NT05-volume-bitmap.md)时另核对簇占用及大簇镜像。大簇卷的第 6 号记录缺失时，可显式尝试[读取卷位图镜像](docs/verification/NT05-bitmap-mirror.md)。升级到 `ntfs/17` 后重建计划与索引。

[错位与双缺盘](docs/verification/NT05-array.md) 核对 19 条 NTFS 流和 3 类追加缺口。

[NTFS 混合流](docs/verification/NT04-mixed.md) 验证压缩、稀疏、命名流、属性列表和局部缺失。ntfs/9 在[删除后](docs/verification/NT04-deleted-mixed.md)分别报告未确认的文件名和数据流。

[重叠提示](docs/verification/NT03-overlap.md) 已删除 NTFS 候选引用同一段存储时单列风险。`ntfs/10` [单独选择一件也能保留已发现的重叠](docs/verification/NT03-filtered-overlap.md)。升级后重建计划和索引。

[原件核对与簇复用](docs/verification/NT03-history.md) 版本页单列每件原件核对结果及汇总。

[查找失名对象](docs/verification/SN02-objects.md) 支持按对象号比较多份报告，保留卷、代次和原目录限制。

[按流名和状态查询](docs/verification/SN01-streams.md) 区分命名流、未命名流和存活、删除、历史对象。

[快照来源](docs/verification/SN02-lvm.md) 核实 LVM2 逻辑卷与版本，单列快照中仍存活的整件交付。

[历史版本查询](docs/verification/SN01-versions.md) 在多个恢复任务中按确认路径核对同号改写、硬链接和独立副本。只记得文件名的一部分时，可用[按名字和大小查找版本](docs/verification/RU03-find.md)。只记得目录名的一部分时，可用 [`--folder-contains`](docs/verification/RU04-folder-find.md) 在任一上级目录里匹配。

[存储限制](docs/verification/PF01-storage.md) 区分空间、配额和单文件大小，单独提示停止信息保存失败。参见[工作区建档失败与续跑判断](docs/verification/PF01-limits.md)。

[边核对来源边查找标记](docs/verification/PF01-scan-with-hash.md) 可为文件雕刻计划增加 `--scan-with-hash`。完整读取授权视图时同步发现签名和文本块，减少一次全范围重读。首个扫描进度须等来源校验完成后才能提交。

[大偏移与完整稀疏镜像](docs/verification/PF01-large.md) 分开记录授权范围、实际读取、交付位置和额外扫描成本。

[小件读取](docs/verification/PF01-read.md) 优化直接源的 GZIP 首个预读窗口，保留解码边界和实际字节计量。

[断点容量](docs/verification/PF01-capacity.md) 默认 16 MiB，计划可显式增加到 64 MiB，完整检查 10 万条小件候选。

[大批量校验](docs/verification/PF01-validation.md) 复用已接受的候选页，并区分剩余校验量与未扫字节。

[批量导出与断点](docs/verification/PF01-publication.md) 交付中可复用固定候选与回执页，保留整个任务目录以便续跑。

[工作目录自检](docs/verification/RU03-workspace.md) 显式运行 `dre selftest --work DIR` 验证可信交付存储，自动生成微型合成镜像，避开待恢复源卷。

[内存自检](docs/verification/RU03-selftest.md) 运行 `dre selftest` 可在选盘前检查内置驱动、合成样本和读量限制，无需工作目录。

[任务诊断](docs/verification/RU03-diagnose.md) 用 `dre diagnose` 读取已保存的进度、停止原因和下一步建议。

[离线交付复核](docs/verification/RU03-verify.md) 用 `dre verify` 校验现有输出与保存的回执。原始设备可以离线。 对已完整交付的 `zip-entry`，可再用 [`dre zip-content`](docs/verification/FC03-zip-receipt.md)核对展开后的内容。默认只返回两种摘要和长度，正文需要单独选择。

[限长预览](docs/verification/RU03-samples.md) 用 `--report-only --preview-budget N` 预先指定整单额度，再用 `dre preview` 批量取样。普通查询不显示正文。

[多文件导出](docs/verification/CP02-workers.md) 用 `--jobs 4` 同时准备多份普通输出，保持交付和回执顺序。默认串行，指定读取预算时保持串行。

[稀疏交付](docs/verification/CP02-sparse.md) `--allow-partial --copy-to-limit --max-payload N` 限制实际写出的文件数据，可同时用 `--max-write` 限制含空洞的逻辑总长。

[按额度交付](docs/verification/CP02-copy-limit.md) 用 `--allow-partial --copy-to-limit --max-write N` 显式允许最后一份输出缩短为片段。可与 `--report-only` 一起预估。

[XFS 阶段选择](docs/verification/CP02-methods.md) 用 `--method journal` 只查日志删除。用 `--method current` 或 `--method no-log` 查现存文件须同时加 `--include-live`。跳过日志时名称未经核实。

[XFS 单卷实验](docs/verification/M2-xfs.md) 通过 `--driver xfs` 读取 v5 分配组、内部日志和目录。[主卷头受损](docs/verification/M3-xfs-backup.md)时，可用 `--method backup` 检查多个次级卷头、分配组和根目录。整组 0 不可读时先用 `--driver xfs --probe-backups` 盘点，再由 `--method surviving-groups` 核对剩余组，名称仅保留相对线索。只有[卷前段](docs/verification/M3-xfs-truncated.md)时，可显式用 `--method truncated` 在完整日志和两个次级组相互印证后按实际字节边界恢复。旧版 [XFS V4](docs/verification/M3-xfs-v4.md) 用显式 `--method v4` 核对两个次级卷头、完整日志和末次 inode 状态，支持短目录和直接 extent。`v4-owners` 还能核对[单块目录和已删除旧名](docs/verification/XF07-v4-block.md)，旧名仅供查找。另可核对[多层分配树和跨记录事务](docs/verification/XF06-v4-trees.md)。对于边界已知、主头和组头完整的卷，`--method v4-primary --list-only` 可[按组定位](docs/verification/XF06-v4-primary.md)，跳过槽位以外的卷头搜索。只问[当前占用](docs/verification/IX02-v4-space.md)时可用 `--method v4-primary --inspect-allocation 4096:8192`。若需排除跨组重复占用，可显式选择[全卷归属核对](docs/verification/IX02-v4-ownership.md) `--method v4-owners`。[XFS 外部日志](docs/verification/M3-xfs-devices.md) 使用 `xfs-log` 角色，核对正常卸载及已提交但未更新盘面的删除。传统实时区用 `xfs-rt` 单独寻址，可与外部日志组合，成员配对依赖调用方。原长未知时，显式 `--method residue` 保留块尾，`--method residue-trim` 估算尾零，两者只允许分片交付。共享范围冲突时记录具体缺口，`--allow-partial` 可交付两端。

[NTFS 单卷实验](docs/verification/M2-ntfs.md) 可通过 `--driver ntfs` 单独运行，读取驻留属性、非驻留属性、[跨记录数据流与命名流](docs/verification/M3-ntlist.md)，检查记录与簇分配。主引导缺失且已知卷尾时，可用 [备用引导与系统区域核对](docs/verification/M3-ntboot.md) 的 `--method backup-boot`。已测 Linux NTFS3 删除样本，Windows 原生仍待验证。

[ext4 单卷实验](docs/verification/M2-ext4.md) 已支持普通镜像内的删除对象、部分 JBD2 历史与缺段交付。用 `--driver ext4` 单独启用。带 `--include-live` 才包含现存文件。`mapped` 表示有映射和可读字节，不保证删除后内容没有变化。

[原始分片](docs/verification/FC08-raw.md) 仅在授权整个区间时使用 `--carve-raw-fragments`，可能包含系统和现存数据。`pkg/rawindex` 按原始块号核对交付位置。

[逐编号检查表](docs/verification/CP03-rows.md) 区分有实测的正例、仍缺的专项对照和未运行的项目。

[三套旧工具的同图核对](docs/verification/CP03-replay.md) 列出已复验的旧版正确结果、交付区间和仍未确认的对象。

[首次验收](docs/verification/M1.md) 在普通文件中发现 Lucene 封装和 [gzip 成员](docs/verification/M2-carving.md)，校验边界与 CRC，按授权写出完整件或已知片段，复读并记录摘要。命令行调用 [Go 库](pkg/dre/dre.go) 的同一组接口。路径和版本没有证据时保持未知。该阶段尚不支持直接打开源设备。

仅在远端隔离实验环境准备合成普通文件。使用独立的真实目录路径，源文件放在两个目录之外。检查计划里的读取范围、目标与预算，批准该计划的 ID 一次即可。计划 ID 用于绑定参数，调用方仍须负责身份和权限控制。

```sh
DRE_REMOTE_LAB=1 scripts/verify.sh
CGO_ENABLED=0 go build -trimpath -o "$LAB/dre" ./cmd/dre
mkdir -m 700 "$LAB/work" "$LAB/output"
"$LAB/dre" plan --source "$IMAGE" --work "$LAB/work" --output "$LAB/output" > "$LAB/plan.json"
# 审阅计划后，用对应的 ID 设置 PLAN_ID
"$LAB/dre" run --plan "$LAB/plan.json" --approve "$PLAN_ID"
"$LAB/dre" query --work "$LAB/work" --job "$PLAN_ID"
"$LAB/dre" explain --work "$LAB/work" --job "$PLAN_ID" --candidate "$CANDIDATE_ID"
# 中断后沿用相同授权
"$LAB/dre" resume --plan "$LAB/plan.json" --approve "$PLAN_ID"
```

`--driver gzip`、`--driver lucene` 可单选或重复指定。`--max-expanded` 限制每个 gzip 成员的解压量。`--read START:LENGTH` 和 `--gap START:LENGTH` 使用镜像绝对字节偏移。`--allow-partial` 允许对边界清楚的缺段件、已知归档前段和仅供核验的历史片段分开交付。`--directory` 限定交付目录，匿名雕刻结果会被保留为线索。`query` 返回最后提交的记录，`resume` 会复核已交付实物。`summary.delivered` 按回执计数，一个原件可能有多个片段。工作目录和输出目录需要可信且独占，输出需支持硬链接。`plan -h` 可查看读取和写入上限。

## 从哪里开始

- [研发路线](docs/ROADMAP.md) 列出 7 个里程碑、87 项任务的依赖、产物与通过条件。
- [架构与接口约定](docs/ARCHITECTURE.md) 定义授权、只读视图、文件候选、分级与恢复凭据。
- [文件系统接入矩阵](docs/FILESYSTEMS.md) 逐项列出已有证据、可直接复用的接口和待补的底层方法。`dre capabilities --details` 查询当前构建实际注册的驱动、版本、恢复方式和解码器，不读取源盘。
- [离线构建和回退核对](docs/verification/GA01-build.md) 记录五种目标的程序摘要、依赖、运行状态和已知限制。
- [文件系统统一验收标准](docs/FS_ACCEPTANCE.md) 给出所有新旧驱动的六项判据、造样方法和[逐驱动复测记录](docs/verification/FS05.md)。可将同一套合成样本交给[独立的 Go 验收程序](docs/verification/IT04-replay.md)重跑。
- [文件系统驱动开发指南](docs/DRIVER_GUIDE.md) 说明第三方注册、只读视图、批次、目录权限和分层目录，并附 [可运行示例](examples/tinyfs/tinyfs.go)。
- [驱动一致性检查](docs/DRIVER_CHECKS.md) 说明怎样在自己的 Go 模块里验证读范围、断点续扫、批量变化和原件摘要。
- [文件系统开发方法与样本索引](docs/FS_METHODS.md) 将 75 项输入对应到 80 个公开入口，提供 50 个仓库外示例。按[来源与架构](docs/SOURCES.md)判断是扩展驱动、存储图还是目录层。
- [验收清单](docs/ACCEPTANCE.md) 区分 29 组行为、45 组存储用例和 246 个格式登记项。
- [中断后继续开发](docs/RESUME.md) 说明从最新代码、未决事项和远端验证记录恢复工作的方法。
- [决策记录](docs/DECISIONS.md) 保留选择技术方案的原因、限制和重新评估条件。

## 开发边界

只对有权读取和恢复的输入工作。源设备不得作为工作盘或输出目标。不要在真实源盘上试运行造样、写入、修复或格式化命令。真实数据、未获公开授权的原有代码、完整镜像、私钥和运行日志不得进入仓库。
