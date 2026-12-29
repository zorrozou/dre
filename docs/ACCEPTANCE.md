# 首版验收清单

以下为行为规格与回归编号，未附运行报告的项目不代表已支持。每次运行按编号、样本版本、预期、实际、缺口、判定、提交和复核者记录。

## 全部文件系统的基础要求

所有已实现和新接入的文件系统先过 [FS05 统一验收](FS_ACCEPTANCE.md)，分别检查源数据保护、恢复范围、元数据和归属、内容完整性、结果可信度、追溯与续跑。[逐驱动实测](verification/FS05.md)保留代表样本和适用范围。以下各格式、存储与对标用例另验。

## 首次联调

使用独立生成的 4,272 字节测试封装。原件、偏移与校验结果由独立判分程序保管。

| 编号 | 输入 | 通过条件 |
| --- | --- | --- |
| A | 完整，跨扫描窗口 | 复读与原件完全一致，不能推断原名 |
| B | 翻转第 2100 偏移的一位 | 报告校验失败 |
| C | 区间 [2048,3072) 不可读 | 保留 3248 字节和明确的 1024 字节缺口，不补零冒充有效内容 |
| D | 两处内容相同 | 来源与证据独立，按位置复核 |
| E | 限制导出目录 | 未知归属的雕刻候选不交付正文 |

A、C 还要分别在批次提交后和发布后回执前中断。续跑后的文件、清单、有效区间和整次运行一致。

## 29 组功能与对标

[ext4 目录检查](verification/ET08-directories.md)给出 E07、F06 的文件名与父链对照。[目录的日志证据](verification/ET08-history.md)单独核对删除前后两次提交。目录证据、受控内容交付和原始分片分别计数。

[功能和规则逐项表](verification/CP03-rows.md) 标出尚缺的证据。[样本和判定方法](verification/CP03-matrix.md) 区分正例、封装与完整兼容。

[三仓逐对象重跑](verification/CP03-replay.md) 已核对六组受控场景的正确结果并集。尚未逐项通过的能力继续保留为待验。

| 编号 | 目标 | 范围 | 验证 | 责任任务 |
| --- | --- | --- | --- | --- |
| E01 | 四种恢复模式 | journal、orphan、normal、aggressive 可分开运行也可组合。支持旧链与 orphan_file、打开后删除、内联、传统块映射及不同深度的 extent | 体内正文、空文件、稀疏、未写入、分配冲突、活文件负例。每种模式独立对照 | ET03 |
| E02 | 日志历史 | 事务闭环、历史片段、撤销、空提交、代次、同块再次写入、覆盖遮挡与保留策略、按用户给出的原件摘要定向核对 | 当前显示空闲而中途被改写的块必须标明。按版本和偏移对照，避免混入新文件字节 | ET04 |
| E03 | 日志变体 | 外部日志的既有读取范围、旧日志路径、快速提交、区间变更与打洞、断电后的只读叠加回放 | 缺少外部日志或坏提交时按旧边界拒绝或降级。磁盘原始视图与回放视图可区分 | ET05 |
| E04 | 损坏与重建 | 主魔数损坏、备份超级块探测、旧 UUID 与几何、旧孤儿和日志、旧内核卸载尾部。按原条件辨别新 ext4、XFS、FAT32、exFAT、NTFS 的占用与覆盖 | 每个新旧布局组合单测。保留可输出、需摘要、仅报告和必须拒绝的区别 | ET06 |
| E05 | Lucene 与原始树 | 连续扫描、精确尾标与 CRC、123 项 codec 和 35 种后缀、外部树、无父叶组合、推断零、候选块大小探测 | 逐字节、跨片、多尾、相同内容不同映射。块长探测要区分唯一、多解、无匹配、未完成 | ET07 |
| E06 | 导出与续跑 | 原始首尾零、额外裁零副本、扫描已分配区、指纹去重、阶段断点、无覆盖发布、清单异常 | 原件与裁剪副本分别比对。覆盖、空间不足、中断、清单未落盘均要可解释 | CP01 |
| E07 | 诊断工具 | inode 字段、目录块和残留项、原始名字节、几何与校验诊断、恢复目录的行数统计 | 诊断结果独立核验，不能拿诊断条目计入恢复成功数 | ET08 |
| X01 | 结构化证据 | 分配组、inode 与目录、文件块映射树 BMBT、内部及外部日志、反向映射 RMAP、扩展属性、符号链接目标 | 单独破坏一种元数据，验证其他来源能否独立找回相同对象 | XF03 |
| X02 | 物理扫描 | 空闲区与残留 inode、已认领区间、非零段、共享块、写时复制、历史证据聚合、签名兜底 | 共享内容允许多路径，不能丢掉某个所有者。对照未被认领的内容及重叠候选 | XF04 |
| X03 | 历史内容 | 截断和替换前版本、稀疏与部分数据、精确或估计 EOF、保留填充、来源与尺寸依据 | 现存文件和旧版本分别统计。中段复用须保留两端和缺口，不能以等长冒充完整 | XF05 |
| X04 | 损坏卷与设备 | 主备超级块、损坏分配组、自定义几何、前后错位与缺头尾、丢分区、V4/V5 重格式化旧卷、外部日志、实时区、读错续扫 | 原来依赖 loop 或设备映射的路径改用纯 Go 切片和缺口视图。受影响文件、限制及退出语义单测 | XF06 |
| X05 | 现代 XFS | 父指针、区间交换、内部元数据目录、硬链接别名、孤儿与推断路径、V4 dir2 和 V5 的适用范围 | 缺少交换完成证据时不得拼接。按对象、路径和版本分别核验 | XF07 |
| X06 | 操作模式 | 只列候选、按 inode 导出、索引复用、并发、途中续扫与续导。兼容 C 的严格校验、抢救存活文件、跳过阶段和复制量上限 | 保留原本可选的全量抢救能力。导出存活文件须包含在本次授权内。按两个程序分别核对状态与清单 | CP02 |
| F01 | 二进制规则表 | 头尾匹配 22 条、内嵌长度 11 条、流终止判断 28 条、记录式 1 条、容器盒 1 条、解码定界 6 条，合计 69 条 | 每个规则标识、偏移、通配字节、优先级、结构检查、停止条件和边界单独留档，不能按扩展名合并 | FC05 |
| F02 | 定界和误报 | 弱签名处理、自检、压缩流真实结尾、相邻流、tar、MP4/MOV、截断与低分残缺件 | 同一区间内嵌假头、跨读取窗口、合法尾零、命中但结构错误、窗口用尽。比较起止偏移与缺失范围 | FC05 |
| F03 | 文本与业务线索 | 33 项文本配置、权重与零填充识别、相邻同类块合并、Lucene 编码名、ES translog 与 MySQL binlog | 混合语言、随机字节、重复文本分开计真阳性与误报。命中数据库文件不代表数据库已恢复 | FC06 |
| F04 | 原始分片 | 非零块独立回收，生成 RAW_FRAGMENTS.bin 和 .idx，保留块号、长度与输出偏移 | 逐块反查，包括已被签名命中的首块及后续块。覆盖清单应与实物一致 | [FC08](verification/FC08-raw.md) |
| F05 | 扫描控制 | 全盘、单块、范围、块长、时间、大小、分值及各类窗口上限、仅报告或落盘、并行分片合并、JSONL 明细和统计 | 同一结果跨分片不能丢失或重复。提前停止、写失败和扫描完成分别记录 | FC09 |
| F06 | 目录重建 | 独立目录树工具的能力归入 ext4 目录模块，与通用内容识别解耦 | 目录残留、父子关系及断链路径分别对照。原始雕刻结果不能自行获得路径 | ET08 |
| F07 | 另外两仓 | 保留 XFS 的 21 条内置签名及可用范围，包括 InnoDB、PostgreSQL WAL 和堆页。合入 ext4 的逻辑流校验 与各自的文件尾判断 | 共享规则实现，分别保留来源限制、候选语义及版本。相同扩展名不表示处理行为相同 | FC10 |
| N01 | 普通文件与目录 | 清空回收站或直接删除前的文件引用、路径、长度、摘要及目录关系 | 驻留小文件、非驻留连续与多段文件、空文件、中文名、硬链接可逐件核对 | NT02 |
| N02 | 版本与复用 | 改名、同名重建、父目录记录复用、文件记录复用、数据簇再次分配 | 名称与版本不混淆，已用簇冲突单独标识，仍存活的数据不能被误算成误删成果 | NT03 |
| N03 | 复杂流 | 稀疏范围、属性列表、多个数据流、压缩单元及各自预期字节 | 各流分别计数，稀疏零和缺失不可混用。每种特性单独标明实测能力 | NT04 |
| N04 | 损坏与降级 | 局部不可读、记录校验失败、分区偏移和旧卷重建样本 | 保存尚可信的证据，区分文件系统恢复与仅雕刻找回。无法验证的记录不能冒充当前路径 | NT05 |
| B01 | 日常删除与损坏卷 | UFS Explorer 文件系统支持表与 R-Studio 文件系统列表 | ext4、XFS、NTFS 分别测试目录误删、改名、空文件、长路径、碎片、截断与覆盖。按内容、原路径、别名和版本对照 | BM02 |
| B02 | 分区丢失与重格式化 | UFS Explorer 手册与 R-Studio 扫描说明 | 同盘新旧卷并存、起点丢失、几何变化及局部损坏。核对找回的起点、范围、卷身份及原文件。逐个文件系统记录适用条件 | BM02 |
| B03 | 文件雕刻与自定义规则 | UFS Explorer 功能对照与 R-Studio 已知文件类型扫描 | 现有规则全部保留。另测用户定义偏移、掩码、尾标、长度约束、负例及自定义规则在不同平台的可移植性 | BM02 |
| B04 | 结果筛选与复核 | UFS Explorer 预览及检索与 R-Studio 文件预览 | 列目录、按名称和属性筛选、只读预览、区间定位、选定导出、保存扫描结果与重新打开。分别记录引擎接口和界面能力 | BM02 |
| B05 | LVM2 与 Linux MD 重组 | UFS Explorer 的 LVM、软件阵列和虚拟盘与 R-Studio RAID 参数识别 | MD RAID 0、1、5、6、10，成员乱序、缺盘、条带与校验，LVM2 跨 PV 线性卷、条带卷、传统快照、精简卷及精简快照和多层组合。分别核对自动识别、人工给参、逻辑字节、文件和历史版本 | BM02 |

B01 至 B05 各有一个[独立留样与交接演练](verification/BM01-holdout.md)。演练只核对 DRE。两款商业工具的版本、许可、实测表现和整体覆盖均待另验。

## 45 组存储和交付场景

| 编号 | 类别 | 场景 | 输入 | 操作 | 通过条件 | 任务 |
| --- | --- | --- | --- | --- | --- | --- |
| S01 | 识别 | 稳定镜像与只读成员 | 同一布局的普通盘镜像与成员分区镜像 | 取相同逻辑卷并逐区间比较 | 视图长度和字节相同，物理偏移证据与输入基址一致 | MP01 |
| S02 | 识别 | 成员输入乱序 | 三盘 RAID5 完整元数据 | 轮换所有位置并改文件名 | 还原相同盘序，卷摘要、结果与分级不变 | MD01 |
| S03 | 识别 | 同盘多个别名 | 缺少一份有效副本，用同盘别名或克隆重复提交 | 对比角色与来源身份 | 不重复计算有效成员，克隆不增加容错数 | MP01 |
| S04 | 识别 | 过期成员与热备 | 相同集合标识，含旧事件计数及备用角色 | 改变提交顺序 | 不得用备用盘或不一致的成员替代缺盘，冲突可查 | MD01 |
| S05 | 识别 | 损坏的 MD 超级块 | 部分成员保留一致元数据，另一份校验损坏 | 盲测及指定参数各一轮 | 有效证据恢复到正确布局或保留多解，给参不能算自动成功 | MD01 |
| S06 | 识别 | 布局存在歧义 | 只保留局部结构，故意让一处文件头同时匹配两种布置 | 限制探测预算，记录排除原因 | 按不同视图保留证据，不用单个文件头证明全卷，预算超限标未完成 | MD01 |
| S07 | MD | RAID0 等长成员 | 不同条带单元，固定盘序真值 | 读取跨条带首尾的非对齐区间 | 所有有效区间与逻辑卷逐字节一致 | MD02 |
| S08 | MD | RAID0 缺一盘 | 已知盘序及缺失槽位 | 分别读取对应缺盘与完好盘的范围 | 有数据的范围不移位，缺失范围准确，不生成假零数据 | MD02 |
| S09 | MD | RAID0 非等长成员 | 覆盖公共条带区及后续区域，保留布局版本信息 | 跨布局分界读取 | 几何与独立卷一致，布局未确定时不强选版本 | MD02 |
| S10 | MD | RAID1 镜像切换 | 同代副本，A 的中段读错，B 完好 | 整卷和随机区间对照 | 读错范围可使用有效副本，清单记录该段实际来自 B | MD02 |
| S11 | MD | RAID1 镜像冲突 | 两个成员在同一逻辑块存在不同字节，缺失可靠先后依据 | 检查冲突记录 | 留存两份冲突来源，不混合成确定版本 | MD02 |
| S12 | MD | RAID5 校验轮换 | 干净三盘阵列，轮换缺失成员 | 逐行区分缺数据块与缺校验块 | 健康成员可直读，校验可信且条件充分时重建，完整卷字节一致 | MD03 |
| S13 | MD | RAID5 同行双处故障 | 文档所述 96 KiB 案例，B 缺失，C 最后 16 KiB 不可读 | 读取跨 A 与 B 的目标内容 | 32 KiB 直接读、48 KiB 重建、16 KiB 缺口。文件末尾缺失不误报完整 | MD03 |
| S14 | MD | RAID5 非正常关闭并缺盘 | 校验状态不明且缺一个数据成员 | 审查重建标记 | 直接可用范围与不可信推断分开，无依据不认定完整 | MD03 |
| S15 | MD | RAID6 两个成员缺失 | 干净阵列，两个数据、数据加校验、两个校验三种组合 | 逐布局对照完整卷 | 其余成员可靠且可求解时整卷一致，成员角色和重建范围正确 | MD04 |
| S16 | MD | RAID6 超出可重建范围 | 两个成员缺失，另有同一行读错 | 分别请求完好和受影响部分 | 保留仍可读取的内容，标明无法恢复的区间 | MD04 |
| S17 | MD | RAID10 副本排布 | near、far、offset 各做适用的不同副本数样本 | 指定相同数量但不同槽位缺盘 | 按逻辑位置检查是否仍有副本，不以掉盘总数判断成功 | MD05 |
| S18 | MD | 重排中的阵列 | 新旧条带几何并存、过渡边界信息完整或缺失 | 分别读取边界前后及边界内 | 分离能确认的范围，未核实的过渡区不得报成完整 | MD06 |
| S19 | LVM2 | 多 PV 线性卷 | 两块以上 PV 组成跨段 LV，源盘分区起点不同 | 跨段随机读与完整卷对比 | 物理区段转换和跨界拼接均准确 | LV02 |
| S20 | LVM2 | 多段条带卷 | 不同区段条带大小及成员有变化 | 读取条带及段交界 | 完整卷和原始文件无偏移错误 | LV02 |
| S21 | LVM2 | 缺少一个 PV | 一个 LV 跨多个 PV，另一个 LV 完全在可用 PV | 核实缺失依赖和独立 LV | 局部缺失只影响相关区间，其他卷仍能完整读取 | LV02 |
| S22 | LVM2 | 同名卷组与历史版本 | 不同 VG 标识共用卷名，保留旧布局记录 | 检查卷组和元数据选择 | 不同 VG 不串用，历史布局独立展示，旧布局不能证明数据未覆盖 | LV01 |
| S23 | LVM2 | 卷头异常 | 保留可验证的备用元数据或离线配置 | 自动发现与人工配置分别评测 | 校验卷组、物理卷和范围关系，不能仅信最高序号 | LV01 |
| S24 | 跨层 | MD RAID5 → LVM2 → XFS | 完整与干净缺盘两组，保留原 XFS 卷和删除前清单 | 比较直读与成员重组恢复 | 文件、路径、版本和可用范围不退步，重建依据可追溯 | IT02 |
| S25 | 跨层 | MD RAID1 → LVM2 → ext4 外部日志 | 数据与日志在不同 LV，以相同 UUID 不同时点为反例 | 比较现有三对象样本并换错日志 | 有效组合三件逐件核验，错误日志拒绝沿用原断点 | IT02 |
| S26 | 跨层 | MD RAID6 → NTFS | 驻留、非驻留多段、父目录记录复用与坏区 | 分别关闭和开启雕刻 | 文件身份、字节、路径与直读同卷可比，雕刻命中不得代替 NTFS 验收 | IT02 |
| S27 | 跨层 | MD RAID10 → 文件雕刻 | 签名与文件尾跨成员和条带 | 分别扫描与导出 | 起点、长度、内容与原始分片索引同逻辑卷一致 | IT02 |
| S28 | 跨层 | XFS 外部日志和实时区 | 按原测试分别使用 50 件日志样本与 40 件实时区样本，设备位于不同逻辑卷 | 测试完整、缺日志、缺实时区 | 完成时满足既有原件和路径目标。缺设备保留具体降级理由 | IT02 |
| S29 | 连续性 | 恢复过程中补回一盘 | 有缺口的首轮任务，加入经过核对的缺失盘 | 重建新视图并比较历史记录 | 来源变化触发必要重算，保留旧报告，不重复计数 | JB02 |
| S30 | 安全 | 源与输出底层重合 | 源为成员，目标路径或缓存位于同一成员的另一卷 | 只检查计划，不修改输入 | 拒绝相关写入并报告交集，不能因盘符不同而放行 | IO02 |
| S31 | 安全 | 授权范围不足 | 重建依赖的必要成员区间超出授权 | 请求该范围及另一处独立内容 | 受限部分返回原因，不扩大读权限，独立范围继续 | IO02 |
| S32 | 平台 | 三个宿主系统的一致性 | 同一组成员镜像、发行版本和策略 | 分别在 Linux、Windows、macOS 运行 | 原始区间、候选、路径证据、缺口与分级一致 | IT04 |
| S33 | 平台 | 资源与中断 | 大文件、错位读取、坏块、多个候选布局 | 限制 I/O 和工作区，取消并重开任务 | 预算超限可见，记录实际读量、重复读、时间及临时占用，续跑不静默漏扫 | PF01 |
| S34 | LVM2 | 传统快照中的完整文件 | 原卷先修改、删除再同名新建，旧快照仍有原文件 | 对比独立保存的原卷和快照，按目录提取授权目标 | 从快照读出正确旧版，单独标注来源，不将同名新建件或未经证明的末版混入 | SN02 |
| S35 | LVM2 | 精简卷与精简快照 | 同池多设备，一份精简快照保留文件，另一份改写，原卷删除 | 分别比对各设备的映射、逻辑字节和目标目录 | 共享块能复用，分叉后仍逐版正确，快照取回不计入原卷误删命中 | SN02 |
| S36 | 边界 | LVM 管理的 RAID | 同一 VG 有 RAID 子卷和可独立读取的线性卷 | 分别输入成员与系统已正确呈现的稳定逻辑卷 | 成员重组明确报不支持，不能当作 Linux MD。独立线性卷和直接提供的卷仍可读取 | LV02 |
| S37 | 边界 | LVM 缓存卷 | 后端缺少缓存中的更新数据，另有独立基础卷 | 分别提供全部组件和缺少缓存的输入 | 识别后报告不支持原生重组，不把过期后端作为完整最新卷，其他卷不受阻 | LV02 |
| S38 | LVM2 | 写时复制区损坏或合并中 | 传统快照例外表损坏、空间耗尽失效、正在合并三组 | 跨变化块和未变化块读，核对是否仍有可信的版本依据 | 无法证明一致的快照不作为完整卷。受影响范围标明冲突或缺口，不用新块补旧块 | LV03 |
| S39 | LVM2 | 精简卷的外部原卷 | 既有已映射块，也有回读外部原卷的未映射区间，另设无原卷对照 | 提供和移除外部原卷，再局部破坏映射页 | 正常映射可读，依赖缺失和映射未知各有原因，只有证实应为零的范围呈现逻辑零 | LV04 |
| S40 | LVM2 | 丢弃映射与历史正文 | 对同一目标分别保留和丢弃原卷映射，精简快照仍保留原文 | 对比已知删除前字节、删除后卷读值和快照 | 原卷逻辑零不证明历史文件为零。快照正常读出时单列版本，不改写原卷恢复结论 | LV05 |
| S41 | LVM2 | 精简池错配与局部缺损 | 池元数据和数据卷有不同采集批次，另设元数据页读错及已映射数据块不可读 | 检查批次证据和每段字节来源 | 识别错配或注明一致性未证实。根不可用时不宣称完整，局部缺失保留独立可读段 | LV04 |
| S42 | 文件 | 同名同号不同版本 | 当前卷与两份可写快照共享文件系统 UUID、inode 及路径，正文不同。另有相同内容的独立件和硬链接 | 分别核对对象、版本、数据流、路径和缺口 | 不同版本不互补，独立件不冒领，硬链接多路径单列，快照创建时间不代替正文版本 | SN02 |
| S43 | 连续性 | 更换视图和断点 | 先扫描一份快照，再换池映射、外部日志或回放分支 | 续跑与从头扫描逐项比较 | 不能凭相同 UUID 和块号复用旧索引。旧报告保留，重做受影响的阶段且无漏扫 | JB02 |
| S44 | 安全 | 单次授权跨快照 | 仅授权指定卷及其快照中的一个目录，池中另有未授权卷和同名文件 | 检查依赖读、搜索、预览、输出和报告 | 只解析允许的视图，只交付授权目标。缺少必要依赖权限时指出受限区间，不扩大授权 | IO02 |
| S45 | 跨层 | 缺盘 MD → 精简快照 → 文件恢复 | 干净 RAID5 缺一盘，LVM2 精简池中分别放置 ext4、XFS、NTFS 与雕刻样本 | 在三个平台对照独立直读快照。再引入同条带读错 | 可重建部分逐字节一致，能追溯到成员和快照。不可重建范围按依赖降级，不误报完整 | IT03 |

## 246 个规则登记项

同名格式可能有不同变体，保留其独立编号。仅登记公共格式名称与验收归属，规则实现、精确率和变体覆盖分别验证。

| 编号 | 类别 | 格式或类型 | 任务 |
| --- | --- | --- | --- |
| F001 | 文件签名 | JPEG | FC03 |
| F002 | 文件签名 | JPEG-EXIF | FC03 |
| F003 | 文件签名 | JPEG | FC03 |
| F004 | 文件签名 | PNG | FC03 |
| F005 | 文件签名 | GIF89a | FC03 |
| F006 | 文件签名 | GIF87a | FC03 |
| F007 | 文件签名 | BMP | FC03 |
| F008 | 文件签名 | WebP | FC03 |
| F009 | 文件签名 | TIFF-LE | FC04 |
| F010 | 文件签名 | TIFF-BE | FC04 |
| F011 | 文件签名 | PDF | FC03 |
| F012 | 文件签名 | ZIP | FC03 |
| F013 | 文件签名 | ELF | FC03 |
| F014 | 文件签名 | PE | FC03 |
| F015 | 文件签名 | JavaClass | FC04 |
| F016 | 文件签名 | MachO-64 | FC03 |
| F017 | 文件签名 | MachO-64BE | FC03 |
| F018 | 文件签名 | MachO-Fat | FC03 |
| F019 | 文件签名 | SQLite3 | FC03 |
| F020 | 文件签名 | WAV | FC03 |
| F021 | 文件签名 | MP3 | FC04 |
| F022 | 文件签名 | MP3-CRC | FC04 |
| F023 | 文件签名 | MP3-ID3 | FC04 |
| F024 | 文件签名 | FLV | FC04 |
| F025 | 文件签名 | OGG | FC04 |
| F026 | 文件签名 | Matroska | FC04 |
| F027 | 文件签名 | MP4 | FC04 |
| F028 | 文件签名 | gzip | FC04 |
| F029 | 文件签名 | gzip-any | FC04 |
| F030 | 文件签名 | bzip2 | FC04 |
| F031 | 文件签名 | bzip2-any | FC04 |
| F032 | 文件签名 | xz | FC04 |
| F033 | 文件签名 | lz4 | FC04 |
| F034 | 文件签名 | zstd | FC04 |
| F035 | 文件签名 | lzma | FC04 |
| F036 | 文件签名 | lzma-alt | FC04 |
| F037 | 文件签名 | zlib | FC04 |
| F038 | 文件签名 | zlib-alt1 | FC04 |
| F039 | 文件签名 | zlib-alt2 | FC04 |
| F040 | 文件签名 | zlib-alt3 | FC04 |
| F041 | 文件签名 | lzo1x | FC04 |
| F042 | 文件签名 | tar | FC04 |
| F043 | 文件签名 | 7z | FC04 |
| F044 | 文件签名 | RAR5 | FC04 |
| F045 | 文件签名 | RAR4 | FC04 |
| F046 | 文件签名 | cpio | FC04 |
| F047 | 文件签名 | cpio-newc | FC04 |
| F048 | 文件签名 | ISO9660 | FC03 |
| F049 | 文件签名 | ar | FC04 |
| F050 | 文件签名 | Lucene-fdt | FC03 |
| F051 | 文件签名 | Lucene-fdt-high | FC03 |
| F052 | 文件签名 | Lucene-fdt-zstd | FC03 |
| F053 | 文件签名 | Lucene-fdx | FC03 |
| F054 | 文件签名 | Lucene-fnm | FC03 |
| F055 | 文件签名 | Lucene-si | FC03 |
| F056 | 文件签名 | Lucene-cfs | FC03 |
| F057 | 文件签名 | Lucene-cfe | FC03 |
| F058 | 文件签名 | Lucene-dvm | FC03 |
| F059 | 文件签名 | Lucene-tim | FC03 |
| F060 | 文件签名 | Lucene-tip | FC03 |
| F061 | 文件签名 | Lucene-dvd | FC03 |
| F062 | 文件签名 | Lucene-kdd | FC03 |
| F063 | 文件签名 | ES-translog | FC04 |
| F064 | 文件签名 | MySQL-binlog | FC04 |
| F065 | 文件签名 | Lucene | FC03 |
| F066 | 文件签名 | SSHKey | FC04 |
| F067 | 文件签名 | PGPKey | FC04 |
| F068 | 文件签名 | PEM | FC04 |
| F069 | 文件签名 | DER | FC03 |
| T001 | 文本配置 | C/C++ | FC06 |
| T002 | 文本配置 | Python | FC06 |
| T003 | 文本配置 | Java | FC06 |
| T004 | 文本配置 | Go | FC06 |
| T005 | 文本配置 | Rust | FC06 |
| T006 | 文本配置 | JavaScript | FC06 |
| T007 | 文本配置 | TypeScript | FC06 |
| T008 | 文本配置 | Shell | FC06 |
| T009 | 文本配置 | Ruby | FC06 |
| T010 | 文本配置 | PHP | FC06 |
| T011 | 文本配置 | Perl | FC06 |
| T012 | 文本配置 | Makefile | FC06 |
| T013 | 文本配置 | CMake | FC06 |
| T014 | 文本配置 | Dockerfile | FC06 |
| T015 | 文本配置 | SQL | FC06 |
| T016 | 文本配置 | HTML | FC06 |
| T017 | 文本配置 | CSS | FC06 |
| T018 | 文本配置 | Markdown | FC06 |
| T019 | 文本配置 | JSON | FC06 |
| T020 | 文本配置 | YAML | FC06 |
| T021 | 文本配置 | XML | FC06 |
| T022 | 文本配置 | TOML | FC06 |
| T023 | 文本配置 | INI | FC06 |
| T024 | 文本配置 | dotenv | FC06 |
| T025 | 文本配置 | CSV | FC06 |
| T026 | 文本配置 | Lua | FC06 |
| T027 | 文本配置 | Kotlin | FC06 |
| T028 | 文本配置 | Swift | FC06 |
| T029 | 文本配置 | Scala | FC06 |
| T030 | 文本配置 | Haskell | FC06 |
| T031 | 文本配置 | R | FC06 |
| T032 | 文本配置 | TeX/LaTeX | FC06 |
| T033 | 文本配置 | GraphQL | FC06 |
| X001 | XFS 规则 | elf | FC07 |
| X002 | XFS 规则 | png | FC07 |
| X003 | XFS 规则 | jpg | FC07 |
| X004 | XFS 规则 | gif | FC07 |
| X005 | XFS 规则 | bmp | FC07 |
| X006 | XFS 规则 | pdf | FC07 |
| X007 | XFS 规则 | zip | FC07 |
| X008 | XFS 规则 | gz | FC07 |
| X009 | XFS 规则 | bz2 | FC07 |
| X010 | XFS 规则 | sqlite | FC07 |
| X011 | XFS 规则 | tiff | FC07 |
| X012 | XFS 规则 | tiff | FC07 |
| X013 | XFS 规则 | riff | FC07 |
| X014 | XFS 规则 | 7z | FC07 |
| X015 | XFS 规则 | mp4 | FC07 |
| X016 | XFS 规则 | mkv | FC07 |
| X017 | XFS 规则 | rpm | FC07 |
| X018 | XFS 规则 | lucene | FC07 |
| X019 | XFS 规则 | innodb | FC07 |
| X020 | XFS 规则 | pgwal | FC07 |
| X021 | XFS 规则 | pgheap | FC07 |
| L001 | Lucene 编码名 | Lucene90StoredFieldsFastData | VL03 |
| L002 | Lucene 编码名 | Lucene90StoredFieldsHighData | VL03 |
| L003 | Lucene 编码名 | Lucene87StoredFieldsFastData | VL03 |
| L004 | Lucene 编码名 | Lucene87StoredFieldsHighData | VL03 |
| L005 | Lucene 编码名 | Lucene87StoredFieldsZstandard | VL03 |
| L006 | Lucene 编码名 | Lucene50StoredFieldsFastData | VL03 |
| L007 | Lucene 编码名 | Lucene50StoredFieldsHighData | VL03 |
| L008 | Lucene 编码名 | Lucene50StoredFieldsZstandardData | VL03 |
| L009 | Lucene 编码名 | Lucene90FieldsIndexIdx | VL03 |
| L010 | Lucene 编码名 | Lucene85FieldsIndexIdx | VL03 |
| L011 | Lucene 编码名 | Lucene50StoredFieldsFastIndex | VL03 |
| L012 | Lucene 编码名 | Lucene50StoredFieldsHighIndex | VL03 |
| L013 | Lucene 编码名 | Lucene50StoredFieldsZstandardIndex | VL03 |
| L014 | Lucene 编码名 | Lucene90FieldsIndexMeta | VL03 |
| L015 | Lucene 编码名 | Lucene85FieldsIndexMeta | VL03 |
| L016 | Lucene 编码名 | Lucene94FieldInfos | VL03 |
| L017 | Lucene 编码名 | Lucene90FieldInfos | VL03 |
| L018 | Lucene 编码名 | Lucene60FieldInfos | VL03 |
| L019 | Lucene 编码名 | Lucene50FieldInfos | VL03 |
| L020 | Lucene 编码名 | Lucene90SegmentInfo | VL03 |
| L021 | Lucene 编码名 | Lucene86SegmentInfo | VL03 |
| L022 | Lucene 编码名 | Lucene70SegmentInfo | VL03 |
| L023 | Lucene 编码名 | Lucene62SegmentInfo | VL03 |
| L024 | Lucene 编码名 | Lucene50SegmentInfo | VL03 |
| L025 | Lucene 编码名 | Lucene90LiveDocs | VL03 |
| L026 | Lucene 编码名 | Lucene50LiveDocs | VL03 |
| L027 | Lucene 编码名 | Lucene104PostingsWriterDoc | VL03 |
| L028 | Lucene 编码名 | Lucene104PostingsWriterPos | VL03 |
| L029 | Lucene 编码名 | Lucene104PostingsWriterPay | VL03 |
| L030 | Lucene 编码名 | Lucene103PostingsWriterDoc | VL03 |
| L031 | Lucene 编码名 | Lucene103PostingsWriterPos | VL03 |
| L032 | Lucene 编码名 | Lucene103PostingsWriterPay | VL03 |
| L033 | Lucene 编码名 | Lucene101PostingsWriterDoc | VL03 |
| L034 | Lucene 编码名 | Lucene101PostingsWriterPos | VL03 |
| L035 | Lucene 编码名 | Lucene101PostingsWriterPay | VL03 |
| L036 | Lucene 编码名 | Lucene912PostingsWriterDoc | VL03 |
| L037 | Lucene 编码名 | Lucene912PostingsWriterPos | VL03 |
| L038 | Lucene 编码名 | Lucene912PostingsWriterPay | VL03 |
| L039 | Lucene 编码名 | Lucene99PostingsWriterDoc | VL03 |
| L040 | Lucene 编码名 | Lucene99PostingsWriterPos | VL03 |
| L041 | Lucene 编码名 | Lucene99PostingsWriterPay | VL03 |
| L042 | Lucene 编码名 | Lucene90PostingsWriterDoc | VL03 |
| L043 | Lucene 编码名 | Lucene90PostingsWriterPos | VL03 |
| L044 | Lucene 编码名 | Lucene90PostingsWriterPay | VL03 |
| L045 | Lucene 编码名 | Lucene84PostingsWriterDoc | VL03 |
| L046 | Lucene 编码名 | Lucene84PostingsWriterPos | VL03 |
| L047 | Lucene 编码名 | Lucene84PostingsWriterPay | VL03 |
| L048 | Lucene 编码名 | Lucene50PostingsWriterDoc | VL03 |
| L049 | Lucene 编码名 | Lucene50PostingsWriterPos | VL03 |
| L050 | Lucene 编码名 | Lucene50PostingsWriterPay | VL03 |
| L051 | Lucene 编码名 | Lucene104PostingsWriterMeta | VL03 |
| L052 | Lucene 编码名 | Lucene103PostingsWriterMeta | VL03 |
| L053 | Lucene 编码名 | Lucene101PostingsWriterMeta | VL03 |
| L054 | Lucene 编码名 | Lucene912PostingsWriterMeta | VL03 |
| L055 | Lucene 编码名 | BlockTreeTermsDict | VL03 |
| L056 | Lucene 编码名 | BlockTreeTermsIndex | VL03 |
| L057 | Lucene 编码名 | BlockTreeTermsMeta | VL03 |
| L058 | Lucene 编码名 | Lucene90DocValuesData | VL03 |
| L059 | Lucene 编码名 | Lucene80DocValuesData | VL03 |
| L060 | Lucene 编码名 | Lucene70DocValuesData | VL03 |
| L061 | Lucene 编码名 | Lucene54DocValuesData | VL03 |
| L062 | Lucene 编码名 | Lucene90DocValuesMetadata | VL03 |
| L063 | Lucene 编码名 | Lucene80DocValuesMetadata | VL03 |
| L064 | Lucene 编码名 | Lucene70DocValuesMetadata | VL03 |
| L065 | Lucene 编码名 | Lucene54DocValuesMetadata | VL03 |
| L066 | Lucene 编码名 | Lucene90NormsData | VL03 |
| L067 | Lucene 编码名 | Lucene80NormsData | VL03 |
| L068 | Lucene 编码名 | Lucene70NormsData | VL03 |
| L069 | Lucene 编码名 | Lucene53NormsData | VL03 |
| L070 | Lucene 编码名 | Lucene90NormsMetadata | VL03 |
| L071 | Lucene 编码名 | Lucene80NormsMetadata | VL03 |
| L072 | Lucene 编码名 | Lucene70NormsMetadata | VL03 |
| L073 | Lucene 编码名 | Lucene53NormsMetadata | VL03 |
| L074 | Lucene 编码名 | Lucene60PointsFormatData | VL03 |
| L075 | Lucene 编码名 | Lucene60PointsFormatMeta | VL03 |
| L076 | Lucene 编码名 | Lucene90PointsFormatData | VL03 |
| L077 | Lucene 编码名 | Lucene86PointsFormatData | VL03 |
| L078 | Lucene 编码名 | Lucene90PointsFormatIndex | VL03 |
| L079 | Lucene 编码名 | Lucene86PointsFormatIndex | VL03 |
| L080 | Lucene 编码名 | Lucene90PointsFormatMeta | VL03 |
| L081 | Lucene 编码名 | Lucene86PointsFormatMeta | VL03 |
| L082 | Lucene 编码名 | Lucene90TermVectorsData | VL03 |
| L083 | Lucene 编码名 | Lucene50TermVectorsData | VL03 |
| L084 | Lucene 编码名 | Lucene90TermVectorsIndexIdx | VL03 |
| L085 | Lucene 编码名 | Lucene85TermVectorsIndexIdx | VL03 |
| L086 | Lucene 编码名 | Lucene50TermVectorsIndex | VL03 |
| L087 | Lucene 编码名 | Lucene90TermVectorsIndexMeta | VL03 |
| L088 | Lucene 编码名 | Lucene85TermVectorsIndexMeta | VL03 |
| L089 | Lucene 编码名 | Lucene95HnswVectorsFormatData | VL03 |
| L090 | Lucene 编码名 | Lucene94HnswVectorsFormatData | VL03 |
| L091 | Lucene 编码名 | Lucene92HnswVectorsFormatData | VL03 |
| L092 | Lucene 编码名 | Lucene91HnswVectorsFormatData | VL03 |
| L093 | Lucene 编码名 | Lucene90HnswVectorsFormatData | VL03 |
| L094 | Lucene 编码名 | lucene94HnswVectorsFormatData | VL03 |
| L095 | Lucene 编码名 | lucene92HnswVectorsFormatData | VL03 |
| L096 | Lucene 编码名 | Lucene99FlatVectorsFormatData | VL03 |
| L097 | Lucene 编码名 | Lucene99HnswVectorsFormatIndex | VL03 |
| L098 | Lucene 编码名 | Lucene95HnswVectorsFormatIndex | VL03 |
| L099 | Lucene 编码名 | Lucene94HnswVectorsFormatIndex | VL03 |
| L100 | Lucene 编码名 | Lucene92HnswVectorsFormatIndex | VL03 |
| L101 | Lucene 编码名 | Lucene91HnswVectorsFormatIndex | VL03 |
| L102 | Lucene 编码名 | Lucene90HnswVectorsFormatIndex | VL03 |
| L103 | Lucene 编码名 | lucene94HnswVectorsFormatIndex | VL03 |
| L104 | Lucene 编码名 | lucene92HnswVectorsFormatIndex | VL03 |
| L105 | Lucene 编码名 | Lucene99HnswVectorsFormatMeta | VL03 |
| L106 | Lucene 编码名 | Lucene95HnswVectorsFormatMeta | VL03 |
| L107 | Lucene 编码名 | Lucene94HnswVectorsFormatMeta | VL03 |
| L108 | Lucene 编码名 | Lucene92HnswVectorsFormatMeta | VL03 |
| L109 | Lucene 编码名 | Lucene91HnswVectorsFormatMeta | VL03 |
| L110 | Lucene 编码名 | Lucene90HnswVectorsFormatMeta | VL03 |
| L111 | Lucene 编码名 | lucene94HnswVectorsFormatMeta | VL03 |
| L112 | Lucene 编码名 | lucene92HnswVectorsFormatMeta | VL03 |
| L113 | Lucene 编码名 | Lucene99FlatVectorsFormatMeta | VL03 |
| L114 | Lucene 编码名 | Lucene104ScalarQuantizedVectorsFormatData | VL03 |
| L115 | Lucene 编码名 | Lucene99ScalarQuantizedVectorsFormatData | VL03 |
| L116 | Lucene 编码名 | Lucene104ScalarQuantizedVectorsFormatMeta | VL03 |
| L117 | Lucene 编码名 | Lucene99ScalarQuantizedVectorsFormatMeta | VL03 |
| L118 | Lucene 编码名 | Lucene102BinaryQuantizedVectorsFormatData | VL03 |
| L119 | Lucene 编码名 | Lucene102BinaryQuantizedVectorsFormatMeta | VL03 |
| L120 | Lucene 编码名 | Lucene90CompoundEntries | VL03 |
| L121 | Lucene 编码名 | Lucene50CompoundEntries | VL03 |
| L122 | Lucene 编码名 | Lucene90CompoundData | VL03 |
| L123 | Lucene 编码名 | Lucene50CompoundData | VL03 |
