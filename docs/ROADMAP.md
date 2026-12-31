# 首版研发路线

任务表是交付目标。请同时查看 [当前进度](../STATUS.md)、[首版进度估算及依据](verification/2026-12-28-progress.md) 与 [独立验收项](ACCEPTANCE.md)。依赖按交付物判断，未完成的上游不能作为通过依据。

| 阶段 | 名称 | 任务数 | 目标 | 通过条件 |
| --- | --- | --- | --- | --- |
| M0 | 基线与接口 | 5 | 固定三仓版本、验收口径、只读接口和样本来源。 | 原工具能力可追溯，模拟输入能注入短读、缺盘和版本变化。 |
| M1 | 首次完整交付 | 10 | 从一份可控镜像找回文件，演示一次授权到复读与续跑。 | 完整、损坏、缺段、重复位置和越权五组结果可复核。 |
| M2 | 四路单卷恢复 | 13 | 在普通镜像上分别运行 ext4、XFS、NTFS 和雕刻。 | 分别关闭其他路径，四组均有独立正确结果和反例。 |
| M3 | 完整迁移与兼容 | 28 | 补齐三仓全部功能、复杂 NTFS、旧用法和共享校验器。 | 逐组覆盖旧入口、已确认的正确结果并集、246 条登记和 NTFS 四组样本。 |
| M4 | 多盘与快照 | 14 | 从原始成员重组 Linux MD 和 LVM2，逐层确认逻辑卷。 | 成员盘与独立直读卷字节一致，重建、冲突、缺口和分叉版本可追溯。 |
| M5 | 联合恢复与跨平台 | 12 | 把四路算法放到重组卷上，接入三平台设备和恢复任务管理。 | 45 项存储用例全部归档，复跑、故障、实机和大盘结果可审计。 |
| M6 | 盲评与发布评审 | 5 | 完成旧工具及商业工具盲评，核对交付包与实测收益。 | 所有必测项有证据，功能退步和误交付清零，明确声明可用范围。 |

## 贯穿各阶段的文件系统验收

FS05 统一执行[六项标准](FS_ACCEPTANCE.md)。驱动开发、公共层迭代和版本升级均复核[当前样本](verification/FS05.md)。驱动名、版本或能力发生变化时，同步维护样本、独立预期和专项验证记录。

## 首次联调的 13 项任务

先推进 CT01、QA01。随后做 CT02、QA02、PL01，再处理 IO01、CM01、JB01。CA01、FC01、VL01 按依赖分别推进。EX01 接入安全交付后由 RU01 串联。BA01 与 EN01 同期独立准备。

## M0 基线与接口

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| BA01 登记三仓能力与入口 | 可开始 | `compat/spec` · 锁定三仓提交、XFS 两个入口和选项表，关联输出、退出码与依赖 | 每项旧功能能追溯到代码和样本需求，版本变化能列出差异 |
| CT01 确定库边界与版本 | 可开始 | `pkg/dre + internal/contracts` · Go 模块目录、请求与授权、批次、视图、候选和错误契约草案 | 单向导入。普通文件、缺盘、历史快照和压缩流均能用同一请求描述 |
| QA01 定义真值与比对方法 | 可开始 | `testkit/oracle` · 对象、代次、流、路径、内容区间、缺口及独立验收清单规范 | 同摘要多对象、空文件、硬链接和同名不同版不重复认领。未执行有独立状态 |
| EN01 准备三系统和对标环境 | 可开始 | `lab/environments` · Linux 造盘、Windows NTFS 样本、macOS 设备测试与两款对标工具环境清单 | 记录平台版本、隔离盘和许可可用性。缺少环境时标出受影响的测试，不能算通过 |
| CT02 提供可控的只读测试视图 | CT01 QA01 | `testkit/view` · 模拟 View 和 ContentMap，返回位置、字节及读取状态。可注入截短、坏区和换版 | 按区间制造中段读错、原生零、重建段和映射变更，各驱动得到相同语义 |

## M1 首次完整交付

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| QA02 准备最小联调样本 | QA01 | `testdata/lucene` · 封存 _1.cfs 原件与位置，派生单字节损坏、缺失区间和重复位置对照 | 原件 4,272 字节，摘要与清单相符。派生样本记录修改偏移，评分数据不交给识别器 |
| IO01 打开只读镜像与隔离工作区 | CT02 | [读取失败隔离与逐驱动对照](verification/IO01-read-failures.md)。`internal/source` · 以 SourceID 打开文件，绑定长度、范围和稳定身份。工作区和输入分离 | 拒绝越界和写回源，正确处理尾部短读与非对齐读取。输入前后摘要相同 |
| PL01 绑定一次授权与任务计划 | CT01 | `internal/policy` · Plan 和 Grant 分开表达成员可读区间、视图、可交付对象、目录及预算 | 授权前不探测内容。超出范围的读取、预览和写出均拒绝，授权内无需逐件确认 |
| CM01 实现逻辑内容读取 | CT02 | `internal/content` · 文件偏移到来源区间、内联数据、零、推断、缺口及变换单元的映射 | 跨边界读取与整段读取一致。缺少变换输入时标明受影响的逻辑范围，不补零 |
| JB01 持久化批次和任务记录 | CT02 | `internal/job` · 任务锁、批次提交、可重建索引和游标。记录输入及算法版本 | 分别在提交前后中断。重放不重复计数，换来源后不复用旧断点 |
| CA01 建立证据与分级模型 | CM01 PL01 | `internal/catalog + resolve` · 关联候选、来源与验证记录，分别判断内容、版本、目录归属和交付权限 | 同内容不同位置保留两份依据。正确内容但未知路径不能当作确定原路径 |
| FC01 分块发现首个 Lucene 候选 | CM01 QA02 | `internal/carve` · 流式窗口、签名起点、扫描覆盖和候选边界，先支持联调样本 | 平移起点令头尾跨 4 KiB 边界。更换窗口后命中位置不变，重叠读取不重复计数 |
| VL01 核验 Lucene 文件尾 | CM01 QA02 | `internal/validate/lucene` · 查找合法结尾、核验 CRC，返回通过、失败或依据不足 | 原件通过，单字节损坏失败，中段缺口为无法判定。多合法结尾保留歧义 |
| EX01 安全写出与复读 | IO01 CA01 JB01 | `internal/export` · 候选稳定命名、独立暂存、无覆盖发布、复读与交付凭据 | 模拟同名、链接跳转、空间不足和发布后进程中断。无覆盖、无越界、无重复交付 |
| RU01 用 CLI 跑通第一次交付 | FC01 VL01 EX01 | `cmd/dre + internal/engine` · Plan、Run、Query、Explain 和 Resume 的最小可用流程，库与命令行返回同一记录 | 通过五组联调。目录限定时无归属正文零交付。续跑后清单、实物与整次运行一致 |

## M2 四路单卷恢复

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| BA02 封存旧工具对照输出 | BA01 QA03 | `testkit/baseline` · 同镜像独立保留 ext4、XFS C 与 Go、filecarver 的命令、版本、清单、实物与缺项 | 跳过、失败和无法核实单列。按原件裁决，不用程序退出码代替评测 |
| QA03 制作文件系统和雕刻样本 | QA01 EN01 | `testdata/single` · 独立冻结 ext4、XFS 误删盘、Windows NTFS 删除前后副本与雕刻语料，留出盲测组 | 包含改名、硬链接、空文件、同名复用、片段和真实噪声。能从原件重算真值 |
| RU02 注册驱动并调度扫描 | CT02 JB01 PL01 | `internal/engine + scheduler` · 驱动登记、Probe、Inventory、Discover、覆盖范围、取消、预算及[按来源限流](verification/RU02-source-rate.md) | 每条路径可独立开关。注入早停后报告未扫范围，多次发现不重复交付 |
| DI01 建立分区与旧卷视图 | IO01 | `internal/layout/partition` · MBR、GPT 主备、分区偏移、错位和截短视图，允许新旧布局并存 | 分区表丢失或主备冲突可单列候选。起点、长度与已知镜像一致，错误偏移不越界 |
| XF01 拆出可导入的 XFS 解析器 | CT02 BA01 | `internal/fs/xfs` · 移出 package main 中的卷几何、分配组、目录、inode 与 BMBT 逻辑，改用 View | 等价镜像与切片得到相同几何和映射。算法包不持有宿主设备句柄 |
| XF02 恢复第一批 XFS 删除对象 | XF01 RU02 CM01 QA03 | `internal/fs/xfs` · 普通误删、别名、缺段记录，向共享候选接口提交映射与目录证据 | 关闭雕刻后找回独立样本。3 MiB 样本按原抢救策略只导出首尾各 1 MiB，列出共享段 |
| ET01 解析 ext4 结构和数据范围 | CT02 BA01 | `internal/fs/ext4` · 超级块、块组、目录、inode、内联、传统块映射和 extent 树 | 逐字节比对普通、稀疏、未写入、[旧式块组](verification/ET-gdt.md)和跨层树样本，损坏节点不引入越界读取 |
| ET02 恢复普通删除与内部日志 | ET01 RU02 CM01 QA03 | `internal/fs/ext4/jbd2` · 从提交事务、撤销和代次恢复历史映射，保留普通扫描候选 | 关闭雕刻后恢复已知普通件，遇到撤销或代次冲突不把新数据算成原件 |
| NT01 识别卷与主文件表记录 | CT02 QA03 | `internal/fs/ntfs` · 引导几何、MFT 定位、多扇区修正和记录序列校验，分开记录有效与损坏位置 | 不同扇区尺寸可读，坏记录局部隔离。不能把当前卷占用检查计作删除恢复 |
| NT02 提取文件名与基本数据流 | NT01 RU02 CM01 | `internal/fs/ntfs` · 从已释放记录解析父引用、驻留与非驻留数据，识别多段文件和硬链接 | 关闭雕刻独立比对 N01 的目录、内容、空文件和别名。存活对象不误计 |
| VL02 复用 gzip 边界校验 | CM01 QA03 | `internal/validate/gzip` · 在裸盘命中和文件逻辑流上共用成员解析与实际 EOF 判断 | 相邻成员、截断、跨块尾零和中间损坏分别验证。不能仅凭相邻判为一个文件 |
| FC02 接入独立全卷扫描 | FC01 VL01 VL02 RU02 QA03 | `internal/carve` · 支持范围、全卷与[分片合并](verification/FC02-shards.md)，注册 gzip 和 Lucene，统一提交候选 | 关闭文件系统驱动后，签名、边界、覆盖和有效字节均与原件相符 |
| IT01 逐路验收单卷恢复 | RU01 DI01 XF02 ET02 NT02 FC02 | `tests/single` · 四条独立报告及同一文件双路径命中的合并报告 | 分别关闭其他三路。将同一 Lucene 文件放入 XFS 误删镜像，两路共享校验且来源可追溯 |

## M3 完整迁移与兼容

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| IX01 统一占用与历史写入索引 | CT02 CM01 | `pkg/usage` · 按视图发布当前占用、已释放区、历史写入与来源可靠性。暴露只读查询 | 测试先写后释放、块共享及时间不明。当前空闲不等于从未覆盖 |
| IX02 移植重格式化后的占用探测 | IX01 XF01 ET01 NT01 | [`pkg/usage`](ALLOCATION.md) · 汇合 ext4、XFS、NTFS、FAT32、exFAT 的占用与可用历史证据，保留原支持边界 | 已知异格式覆盖命中正确区间，缺失证据标未知。FAT32 和 exFAT 仅提供占用线索。XFS V4 可[按组查询](verification/IX02-v4-space.md)，或[全卷交叉核对](verification/IX02-v4-ownership.md)，暂不据此授权雕刻 |
| ET03 补齐四种模式和孤儿恢复 | ET02 IX01 | `internal/fs/ext4` · 保留 journal、orphan、normal、aggressive 单独与组合入口，支持旧链和 orphan_file | [单叶索引文件](verification/ET03-open-leaf.md)、[多叶及中间索引页](verification/ET03-open-leaves.md)、[分两次转写](verification/ET03-staged-reservation.md)、[部分预留转写](verification/ET03-partial-reservation.md)、[预留区写入后关闭](verification/ET03-filled-reservations.md)及[旧链 14 次同图](verification/M3-orphan.md)，删除仍打开、无链接、普通活文件反例和组合结果逐件对照，重叠候选不重交 |
| ET04 核对日志历史与覆盖 | ET02 IX01 | `internal/fs/ext4/jbd2` · 处理事务片段、撤销、空提交、后续覆写、遮挡、保留策略与摘要匹配 | 已再次写入后释放的范围不作原文。[正常卸载后的局部缺读](verification/ET04-retained.md)已核对 42 组缺口。对比历史名称、代次、缺口和冲突清单 |
| ET05 移植外部日志和只读回放 | ET04 DI01 | `internal/fs/ext4/jbd2` · 分别实现日志设备绑定、快速提交、打洞和断电后的只读叠加 | [独立日志与终态](verification/M3-extjournal.md) 16 次同图。[外部活动环](verification/ET05-external-window.md) 12 次查询及[三个块大小的正文恢复](verification/ET05-external-replay.md)。[同页多文件截断](verification/ET05-per-inode.md)核对三张镜像的 12 件。[公共回放视图](REPLAY.md)已验证字节地址与原始来源。[内部日志回放](verification/M3-active.md)已核对 24 次同图共 85 个输出。另可[指定提交](verification/JB02-ext4-point.md)并隔离后续事务。[快速提交区](verification/M3-fast-commit.md)已核对 49 份日志，新建、已有文件改写和删除共通过 181 次同图对照，独立 21 组核对版本与地址。换错日志、提交损坏、截短时按依据拒绝或降级 |
| ET06 恢复损坏和重格式化旧卷 | ET03 ET05 IX02 | `internal/fs/ext4/history` · 备份超级块、旧几何与 UUID、旧孤儿及日志，跨格式冲突裁决 | [主超级块丢失、主表重建](verification/M3-ext-backup.md)分别核对 6 种、7 种布局。[旧身份盘点](BACKUPS.md)已核对 5 种新卷。[旧日志内联恢复](verification/M3-prior-journal.md)已验证 FAT32、NTFS、exFAT 三类。[摘要定向恢复](verification/M3-extent-digest.md)已验证 42 项加 2 件大文件。[新卷初始分配](verification/M3-initial.md)31 组同图对照相符。[原位旧孤儿](verification/M3-prior-orphan.md)通过 16 组对照及另 18 张镜像。[旧名单日志](verification/M3-orphan-log.md)已验证 67 组，[末笔未提交时的原位核对](verification/M3-orphan-home.md)另 8 组，继续核对旧内核。可直接交付、需摘要、仅线索和拒绝四类行为均可重现 |
| ET07 恢复原始 extent 与无父叶 | ET01 VL03 | `internal/fs/ext4/raw` · 外部树、无父叶组合、块长探测、假定零及 Lucene 跨片校验、[GZIP 首成员](verification/ET07-gzip.md)及 [ZIP 归档](verification/ET07-zip.md) | 唯一解、多解、未完成分开。可用区间与真实文件相符，推测零不标作已验证内容 |
| ET08 保留诊断与目录重建 | ET01 RU02 | [核对索引目录的空提交](verification/ET08-index-empty.md)、[当前路径的中间页](verification/ET08-index-nodes.md)和[多层历史子目录名](verification/ET08-index-branches.md)。`internal/fs/ext4/dir + diagnose` · inode、目录残留、目录树、名字节、几何诊断和导出统计接口 | 损坏父链、残名及原始字节逐项核对。诊断和文件交付分开计数 |
| XF03 补齐结构化证据 | XF02 IX01 | [共享块与改名文件的分步释放](verification/XF03-shared-retirement.md)和[重复清空记录](verification/XF03-empty-checkpoints.md)，另查[稀疏区间](verification/XF03-sparse-retirement.md)和[待修复状态](verification/XF03-repair.md)。`internal/fs/xfs` · 反向映射、日志、扩展属性与符号链接目标，保留 C 版独有结构解析 | 逐类破坏元数据，核对各来源独立结果和冲突，能追溯来源 |
| XF04 移植物理扫描与归属 | XF02 IX01 FC07 | `internal/fs/xfs/scan` · 空闲与已认领区、非零范围、残留 inode、共享块、写时复制与签名兜底 | 交叉验证共享所有者、未归属片段和重叠。新命中不能挤掉旧正确件。另核对 [V4 空闲雕刻](verification/FC07-v4-free.md) |
| XF05 判定历史版本与真实长度 | XF03 XF04 | `internal/fs/xfs/history` · 恢复截断或替换前版本、稀疏与部分输出、保留填充及 EOF 更新 | 严格、抢救、估算长度和实际导出逐一比较，不能把等长补零计为完整 |
| XF06 处理损坏卷与附属设备 | XF03 DI01 | `internal/fs/xfs/device` · V4/V5 旧卷、备份几何、损坏分配组、错位截短、外部日志、实时区和读错续扫 | 已有外部日志 50 件、实时区 40 件样本分别核验。[V5 次级卷头](verification/M3-xfs-backup.md)核对主扇区损坏和整个第 0 组缺失。三组分别恢复 21、24、21 件，七处中断通过。用[截短视图](TRUNCATED.md)处理[卷尾缺失](verification/M3-xfs-truncated.md)，27 种情况含 18 个前缀。[V4 短目录及 V5 非稀疏布局](verification/M3-xfs-v4.md)已复验。另可按[已知 V4 卷边界](verification/XF06-v4-primary.md)快速核对各组。已核对[多层分配树与多记录事务](verification/XF06-v4-trees.md)、[单块目录与历史空槽](verification/XF07-v4-block.md)。[整组注销](verification/XF06-deferred-chunk.md)与延后释放按相邻提交分开核对。[两项释放交错](verification/XF06-shared-completion.md)时还需核对下一次完成和第二段空间变化。V4 多层树、块目录、起点与内部日志缺失另验。缺设备不影响独立文件 |
| XF07 恢复目录别名和现代特性 | XF03 | [已核对最后两个硬链接和同名替换](verification/XF07-final-names.md)、[重复清空](verification/XF07-clear-history.md)、[两页目录的历史条目](verification/XF07-leaf-history.md)、[日志页边界](verification/XF07-log-boundaries.md)、[事务跨页](verification/XF07-frame-tail.md)、[共用证据](verification/XF07-shared-evidence.md)、[未链接链表](verification/XF07-unlinked-buckets.md)与[多叶索引下的名称](verification/XF07-node-history.md)及[后续改名](verification/XF07-node-updates.md)，同时核对[目录扩展与分步删除](verification/XF07-leaf-growth.md)。另见[区间交换后的当前内容](verification/XF07-exchange.md)、[父目录指针](verification/XF07-parent.md)、[独立属性页](verification/XF07-parent-trees.md)及[用户属性和链接目标](verification/XF07-parent-streams.md)。旧卷另见 [V4 二级目录索引](verification/XF07-v4-depth.md)。`internal/fs/xfs/dir` · 父指针、目录格式、元数据目录、区间交换、硬链接、孤儿路径与旧名称证据 | 改名后删除时保留可信别名并标过期旧名。交换未完成时不拼接两个版本 |
| NT03 判定目录失效和簇复用 | NT02 IX01 | `internal/fs/ntfs/history` · 分别读取记录位图和卷位图，核验父引用、序列号、数据簇与时间关系 | [小目录记录](verification/NT03-resident-index.md)、[大目录外置页](verification/NT03-directory-pages.md)与[根目录页](verification/NT03-root-index.md)提供的名称线索均不授予目录权限。N02 中[单独选择时保留重叠提醒](verification/NT03-filtered-overlap.md)，同名重建、记录复用、簇复用和父目录复用不误关联 |
| NT04 恢复多流与压缩单元 | NT02 CM01 | `internal/fs/ntfs/stream` · 属性列表和扩展记录拼接、命名流、稀疏、有效长度与压缩单元映射 | N03 按流比对原件。缺一段压缩输入时只保留可证实范围，不拿物理字节代替解压结果 |
| NT05 恢复局部损坏的记录 | NT03 NT04 DI01 | `internal/fs/ntfs/salvage` · 主文件表部分不可读、旧卷定位与受损记录分级，保留损坏范围。已验证[主引导缺失和系统区间隔离](verification/M3-ntboot.md)、[分段主文件表](verification/NT05-linked.md)、[跨簇外置列表](verification/NT05-external.md)、[记录位图分段](verification/NT05-record-bitmap.md)、[同槽的两个实例](verification/NT05-packed-records.md)、[卷位图分段](verification/NT05-volume-bitmap.md)、[卷位图镜像](verification/NT05-bitmap-mirror.md) | N04 分列可证实文件、片段、雕刻和未验证目录，失效记录不生成确定路径 |
| VL03 迁移 Lucene 分类与多尾处理 | VL01 BA01 | `internal/validate/lucene` · 123 条编码名、35 种后缀、别名、逻辑流与多尾检查器 | 88 份原件及对应改动件独立复测。分类、协议合法、整套索引可读分别记录 |
| FC03 迁移固定头尾和长度规则 | FC02 BA01 | [复合文档](verification/FC03-cfb.md)、[BIFF8 工作簿](verification/FC03-biff.md) · [XLSX](verification/FC03-xlsx.md) · [EMF 绘图](verification/FC03-emf.md) · `internal/validate/binary` · 头尾 22 条、内嵌长度 11 条，保留偏移、通配符、优先级及上限 | 每条有命中和拒绝样本，跨分片、错误长度与尾部多余字节逐一核验 |
| FC04 迁移流式和结构定界 | FC02 BA01 | `internal/validate/stream` · 流终止 28 条、记录式 1 条、容器盒 1 条、解码定界 6 条 | 逐条核对真实结束位置。含相邻流、截断、合法尾零、tar 和 MP4 结构反例 |
| FC05 复核二进制规则与误报 | FC03 FC04 | `internal/carve/registry` · 69 条注册的自检、弱签名裁决、可移植自定义规则与预算检查 | 逐项核对名称、偏移、边界及误报。重叠和嵌套按实际身份计数，输入规则不可执行代码 |
| FC06 迁移文本与业务线索 | FC02 BA01 | `internal/carve/text` · 33 项文本配置、相邻块合并、零填充、未知回退、translog 与 binlog 特判 | 混合语言、噪声、不同分片和阈值对照旧结果。业务签名命中仅认作线索 |
| FC07 提取 XFS 内置签名 | XF01 FC02 | `internal/validate/xfs` · 21 条 XFS 规则及适用范围，复用格式检查并保留 XFS 特有限制 | 逐条对照空闲区、已认领范围和 EOF。InnoDB、WAL 与堆页分别留证 |
| FC08 保留非零原始片段 | FC02 EX01 | `internal/carve/raw` · 按原单位生成 RAW_FRAGMENTS.bin、索引和对应字节映射 | 逐块反查命中首块及后续块、非整块尾部和空区，实物与索引双向一致 |
| FC09 恢复全部旧扫描选项 | FC05 FC06 FC08 RU02 | [纯雕刻](verification/FC09-index.md)及[混合任务](verification/FC09-mixed-index.md)保存已定位的标记，可[从已审阅的清单点选交付](verification/FC09-index-selection.md)。`compat/filecarver` · 全盘、范围、单块、窗口、时间、分值、并发合并、仅报告、JSONL 和统计 | 提前停止显示未扫范围。被筛除件不落盘。不同分片和线程结果一致 |
| FC10 核对跨仓共享规则 | FC05 FC07 VL03 ET07 XF04 | `internal/validate` · 同格式共用校验逻辑，各来源保留独立命中与失败语义 | 三条来源的逻辑文件和裸盘命中独立比对，保留所有有效版本和可用字节 |
| CP01 兼容 ext4 输出与续跑 | ET06 ET07 ET08 EX01 | `compat/ext4` · 原名与代号、指纹去重、额外裁零副本、含已分配区扫描、旧参数与清单转换 | 保留原始首尾零。恢复、诊断、断点重扫及异常退出与已登记语义一致 |
| CP02 兼容 XFS 两套入口 | XF05 XF06 XF07 EX01 | `compat/xfs` · 支持只列候选、按 inode 选取、严格与抢救、活文件授权、阶段开关、索引、续跑与复制上限 | 逐入口核对参数、退出码和清单。列表无正文导出，实际读量独立记录 |
| CP03 逐项裁决三仓与 NTFS | BA02 IT01 CP01 CP02 NT05 FC09 FC10 | `tests/parity` · 提交旧操作到新入口映射、每项命中的原件证据和独立差异表 | 三仓全部正确结果取并集。每个选项有正反例。遗漏有效能力、跳过或未核实均不能通过 |

## M4 多盘与快照

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| QA04 封存阵列与卷真值 | QA01 EN01 | `testdata/storage` · [逐成员核对外部采集清单](verification/MP01-capture.md)。保存同批次成员、独立直读卷与快照、盘序、条带和变更顺序。制作损坏副本 | 当前卷与每份快照单独校核。采集时点不一致的样本仅用作负例，布局答案与输入分离 |
| MP01 建立多来源视图图谱 | CT02 IO01 DI01 | `internal/layout` · 按来源角色分组，发现分区、阵列和逻辑卷依赖，检查环、别名、基址和整数边界 | [直接成员](verification/MP01-md-direct.md)、[分区切片](verification/MP01-md-compose.md)和等价镜像一致。别名、克隆不增加冗余，循环依赖单独拒绝 |
| MD01 识别成员与布局假设 | MP01 QA04 | `internal/layout/md/probe` · 核验 MD 0.90 与 1.x 适用布局、槽位、事件计数、数据偏移和备用成员 | 随机换序、旧盘、热备、损坏或歧义元数据逐一核对。[显式确认缺失槽位](verification/MP01-md-missing.md)，将手工指定参数与自动判定分开 |
| MD02 实现 RAID0 与 RAID1 | MD01 | `internal/layout/md` · 条带分区、非等长区域、同代镜像选择和坏区回退 | 跨区间逐字节核对。缺条带不移位，不一致镜像保留两份依据 |
| MD03 实现 RAID5 缺盘读取 | MD01 | `internal/layout/md` · 按布局定位数据和校验单元，按区间处理缺盘及校验状态 | 96 KiB 样本应得直读 32、重建 48、缺失 16 KiB。非正常关闭时不能认定校验可靠 |
| MD04 实现 RAID6 双校验读取 | MD03 | `internal/layout/md` · 实现支持布局的双校验映射和可重建区间判定 | 分别缺两个数据成员、数据与校验、两个校验。再引入读错，不误报超出能力的区间 |
| MD05 实现 RAID10 副本映射 | MD01 | `internal/layout/md` · 支持 near、far、offset 副本分布与跨边界读取 | 相同掉盘数换不同槽位，逐段比较剩余副本和缺失区间 |
| MD06 处理同步和重排中的阵列 | MD02 MD04 MD05 | `internal/layout/md` · 按过渡边界选择新旧几何，分离确定、推断与未知区域 | 跨越已迁移、未迁移和边界不明区域，保留可确认字节，不拼出无依据的整卷 |
| LV01 识别卷组与历史布局 | MP01 QA04 | `internal/layout/lvm2` · 解析 PV、VG、LV 与版本，核对备份元数据、同名卷组和段引用 | 区分同名卷与不同批次。冲突版本分开。不能凭最大序号选定或证明历史正文 |
| LV02 映射基础卷并隔离不支持段 | LV01 | `internal/layout/lvm2` · 实现线性、多段、跨 PV 和条带。识别自管 RAID 和缓存卷，限制影响范围 | 丢失 PV 仅影响相关段。拒绝把子卷或过期后端当最新卷。独立 LV 与已呈现稳定卷可读 |
| LV03 读取传统快照 | LV02 | `internal/layout/lvm2` · 解析例外表、原卷和写时复制区，[按未改写区读取](verification/LV03-origin-reads.md)，保持快照分支的映射和例外记录 | 核对变化与未变化的区间。快照失效、合并中或例外表损坏时不能以原卷代替 |
| LV04 解析精简池与设备映射 | LV02 | `internal/layout/lvm2/thin` · 校核池数据和元数据批次、已提交映射树、设备号、逻辑块及外部原卷 | 映射缺损、已确认未分配、缺外部原卷及已映射数据不可读均能区别 |
| LV05 还原精简快照分叉 | LV04 | [同页连续读取与逐块证据](verification/SN02-thin-contiguous.md) · 区分共享和改写块、丢弃映射、可写快照及现卷状态，为各视图单独编号 | 分别对照丢弃与保留映射两组。当前卷逻辑零不能证明历史原文，分支不互补 |
| MP02 复核层叠映射与区间溯源 | LV03 LV05 MD06 | [传统快照与缺盘阵列](verification/MP02-classic-stack.md) · 按区间展开跨层依赖，保存快照块、阵列行、参与盘和取值依据 | 与直读卷逐段比对，抽查非对齐请求、跨层短读、不同输入顺序，能反查每段来源 |

## M5 联合恢复与跨平台

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| OS01 Linux 只读设备接入 | IO01 EN01 PL01 | `internal/platform/linux` · 读取设备身份、扇区和容量，查询占用与底层映射，目标盘安全写出 | 实机独立测试盘验证权限、同盘拒绝、对齐和短读。源盘摘要不变 |
| OS02 Windows 原始盘与目标文件名 | IO01 EN01 PL01 | `internal/platform/windows` · 只读打开离线盘、对齐与卷盘映射，适配保留名、大小写及无覆盖写出 | 实机核对 512 B 和 4 KiB 设备条件，不同盘符同源必须拒绝。非法名称保留原始证据 |
| OS03 macOS 只读设备与稀疏读取 | IO01 EN01 PL01 | `internal/platform/darwin` · 查询设备身份和容量，隔离平台稀疏跳读与任务锁语义 | 开启与关闭跳读结果一致，签名跨洞不漏。独立设备、来源变化和锁冲突实机验证 |
| RU03 完成查询、预览和诊断接口 | RU01 RU02 CA01 | [大批量离线索引](verification/RU03-catalog.md)、[多次交付清点](verification/RU03-inventory.md)、[按选择查询及分词对照](verification/RU03-selected.md)、[跨任务名称和大小查询](verification/RU03-find.md)、[目录线索筛选](verification/RU03-directory-hints.md)、[XFS V4 目录观察](verification/XF07-v4-slots.md) · `pkg/dre + internal/report` · 能力查询、布局、筛选、分页、限长预览、复核、诊断、自检、结构化摘要和 CLI 入口 | 相同请求在库与 CLI 输出等价。预览受范围限制，未经许可不读正文，不执行恢复文件 |
| RU04 在已恢复的表格中查找文字 | RU03 FC03 | [XLSX 坐标查询](verification/RU04-xlsx-text.md)、[BIFF8 查询](verification/RU04-biff-text.md) · `pkg/filecheck`、[基于交付回执的只读查询](verification/RU04-workbook-receipt.md)、[逐份核对与按内容分组](verification/RU04-workbook-batch.md) | 先核验整件与引用，严格限制输出。独立检查命中顺序、隐藏工作表、错配、截断和回执更换。未获完整证据时不能报告为零命中 |
| SN01 查找快照内仍存在的文件 | ET01 XF01 NT02 RU02 PL01 | `internal/fs + internal/engine` · 三个文件系统按目录遍历历史视图，存活文件提取与误删扫描分开提交 | 用普通卷模拟多份历史视图。同目录同名改写后能取回旧版，越权目录无交付 |
| SN02 分开核验快照与当前卷 | SN01 LV03 LV05 RU03 | [精简快照范围验证](verification/SN02-thin-scope.md)与[传统快照逐次核对](verification/SN02-classic-scope.md)。`internal/resolve + internal/report` · 列出历史视图、版本差异、候选依据及授权内交付路径 | 传统和精简快照分别提取可访问文件，保留同号异文、同文异件与硬链接。快照取回单列 |
| JB02 重开与故障恢复 | JB01 EX01 MP02 RU03 | `internal/job + tests/restart` · 按来源、布局、规则、授权与[分段指纹](verification/JB02-batch-index.md)判断[新视图的重算范围](verification/JB02-index-refresh.md)，核对[精简快照与缺口补回](verification/JB02-thin-refresh.md)及[同次读取更新](verification/JB02-stream-refresh.md)，[分别计量 CPU 和读量](verification/JB02-refresh-profile.md)，[列出可选提交](verification/JB02-replay-catalog.md)并[核对回放分支和断点](verification/JB02-replay-isolation.md)，继续验证跨分支的局部重算 | 扫描、导出、建链、列表、发布后回执前五处中断，重开两次与全量结果一致 |
| IO02 全链路隔离和越权检查 | OS01 OS02 OS03 SN02 MP02 | [索引与 LVM 选择冲突](verification/IO02-index-volume.md)、[回放点冲突](verification/IO02-replay-scope.md)、[采集清单冲突](verification/IO02-capture-scope.md)、[缺口冲突](verification/IO02-index-gaps.md) · 追溯工作区与输出的所有底层来源，核实依赖读、预览、交付和盘符别名 | 无源写入、无未授权读取与导出、无同名覆盖。缺权限时其他获准范围可继续 |
| IT02 验证 MD 与四条恢复路径 | IT01 MP02 ET05 XF06 NT04 FC08 | `tests/stack` · 组合 RAID5 与 XFS、RAID1 与 ext4 外部日志、RAID6 与 NTFS、RAID10 与雕刻等布局 | 逐项先比逻辑字节，再比对象、流、路径及片段。错配日志、缺盘和坏区分别验收。共享 LV 已验证[RAID5/6](verification/IT02-replay-raid.md)、[镜像和缺盘续跑](verification/IT02-replay-resume.md)、[RAID0/10](verification/IT02-replay-stripes.md) |
| IT03 检验缺盘阵列上的精简快照 | IT02 SN02 JB02 IO02 | [ext4 两份精简快照](verification/IT03-thin-stack.md)、[文件关闭前后与日志缺读](verification/IO02-index-gaps.md)、[NTFS 多流与轮转校验](verification/IT03-ntfs-thin.md)、[XFS 三个时间点](verification/IT03-xfs-thin.md)、[分步删除](verification/IT03-split-retirement.md)、[再次更新空文件记录](verification/XF03-empty-checkpoints.md)与[雕刻和分配核对](verification/IT03-carve-thin.md) · 冻结 RAID5 缺一盘、LVM2 精简池和不同文件系统快照，在三系统运行 | 同条带再损一处时只降级依赖区间。能说明每段从哪个分支、成员及校验信息取得 |
| PF01 验证资源限制和极端输入 | IT02 JB02 RU03 | [大偏移及整图测量](verification/PF01-large.md)、[合并读取](verification/PF01-scan-with-hash.md)、[实际读取区间](verification/PF01-read-windows.md)、[逐线程完整性](verification/PF01-thread-observation.md)与[任务内缓冲区](verification/IO01-job-buffer.md)。 `tests/scale` · 大盘及多快照、海量候选、异常长度、递归容器、读量和内存限制、磁盘耗尽报告 | 记录首次发现、峰值内存、临时空间、读取放大和重读量。触限显式列出未处理部分 |
| IT04 三平台一致性和全量回归 | IT03 PF01 CP03 | [同一份 FS05 样本的原生复验](verification/IT04-replay.md)、[35 组 MD 阵列重放](verification/IT04-storage.md)、[20 组 LVM2 重放](verification/IT04-lvm.md)和[12 组 S45 跨层复验](verification/IT04-thin-stack.md)。`tests/crossplatform` · 对同一镜像、算法版本和策略核对三平台。独立列出原始设备与镜像测试 | 45 项存储用例逐项留证。三平台的内容、原始路径证据、版本、缺口和分级一致，合法导出名差异单列 |

## M6 盲评与发布评审

| 编号与任务 | 直接前置 | 模块与交付物 | 验收条件 |
| --- | --- | --- | --- |
| BM01 先留出商业工具盲测对照 | QA03 QA04 EN01 | [五项子场景与分档演练](verification/BM01-holdout.md)及[实物封存](verification/BM01-exports.md)。`lab/benchmark` · 记录两款产品实际版本与授权能力，冻结 B01 至 B05 的输入、参数、盲评答案及原始结果 | 相同镜像、目标和硬件。默认、深扫、自动识别、人工参数分开。无法导出时不计完整恢复 |
| BM02 逐件比较两款商业工具 | BM01 IT04 | [逐件评分](verification/BM02-scores.md)及[同图逐件对照](verification/BM02-pairs.md)。`tests/benchmark` · 分别对照 UFS Explorer Professional Recovery 与 R-Studio Technician，列出每场景差异 | 所有已核实正确的目标对象、路径、流、版本和可用区间均保留。误归属与误报完整不增加 |
| BM03 度量工具复用收益 | RU03 IT01 | [首次、追问与续跑同图对照](verification/BM03-reuse.md) 已固定共同验收。[按名字查找](verification/RU03-brief.md)和[离线目录筛选](verification/BM03-directory-replies.md)另计工具各页回复。 `tests/reuse` · 同模型、同样本和同目标下对照临时脚本与 DRE，记录首次恢复、补充摘要和中断续跑 | 统一统计输入输出 token、缓存命中、工具调用、人工步骤、耗时和物理读取。质量不同的结果不合并计算节省 |
| GA01 核查独立发行包与回退 | IT04 | [离线构建及依赖清单](verification/GA01-build.md)、[单程序实验包](verification/GA01-bundles.md)、[旧作业回退](verification/GA01-rollback.md)和[重复清空复验](verification/GA01-checkpoints.md)。`release/verify` · 三平台纯 Go 构建、依赖许可证和规则版本清单，干净环境冒烟，旧工具与任务记录回退说明 | CGO 关闭，无需外部恢复程序、解释器或 C 解析库。每个声明平台有实际运行证据 |
| GA02 提交首版发布评审 | GA01 BM02 BM03 | `release/evidence` · 复查远端基线、规则、设备矩阵、用例、事故级差异、成本和遗留限制，形成签核材料 | 全部必测项已执行，零安全违规、静默漏扫和正确结果退步。出现差异先修复重测，评审通过与实际发布分开 |
