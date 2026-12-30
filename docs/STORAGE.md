# 组合多个只读来源

## 适用场景

已知两份或更多分卷的顺序，或者掌握硬件控制器的有效数据起点、成员顺序和条带大小时，可以直接在内存中建立只读映射。文件系统、分区和雕刻模块仍使用相同的字节视图。没有把原件重新写成整盘副本的步骤。盘序未知时不要把随意尝试的一个顺序当成已验证的布局。Linux MD 可按元数据读取，详见 [MD 操作](MD.md)。[校验重建](verification/M4-md.md) 已有缺盘样本。已对照[缺盘阵列、精简快照与四项恢复](verification/M4-graph.md)的文件结果和整卷摘要。

LVM2 物理卷可用 [`--inspect-lvm`](LVM.md) 核对标签、成员身份与不同代次的元数据。Linux MD 成员可用 [`--inspect-md`](MD.md) 单独核验元数据，检查盘序、槽位与事件。输入为整盘时，在相应检查选项后加 `--member-partitions`，定位完整分区中的 [MD 成员](verification/MP01-md-partitions.md)或 [LVM2 物理卷](verification/MP01-lvm-partitions.md)。用 [`dre compose --plan … --list`](verification/RU03-storage-choices.md) 从已保存的检查中选择目标。核对后可用 [`dre compose --plan … --array …`](verification/MP01-md-compose.md) 生成下一步配置。[离线检查](verification/MP02-assembly-records.md)重新计算每个组装层的结构和边界。完成物理卷检查后可按[卷组文本和目标逻辑卷](verification/MP01-lvm-compose.md)继续生成文件系统输入。

[离线 NAND 采集](NAND.md) 支持主区、主区与带外区交错、数据和标签分开三个布局。主区与标签可以分别创建视图。几何参数、采集报告和坏块状态纳入计划。

[UBI 逻辑卷](UBI.md) 可以接到完整主数据区或 NAND 后面。按卷名与精确长度校验，装配后供上层驱动读取。空缺按原逻辑位置保留。

有可信的外部采集清单时可显式批准[物理成员的整段校验](verification/MP01-capture.md)。批次标识和摘要绑定计划，实际读取按成员计入预算。

## 显式使用设备成员

在支持 `linux-block` 的实验环境，给指定成员增加 `"device":true`，例如 `{"id":"d0","device":true,"path":"选定的设备节点"}`。其他成员仍按普通镜像处理。使用 `--storage` 时不要再传单源 `--device`。每个成员的 `read` 和 `gaps` 均按节点内字节计算，分区节点从自己的零点起算。

两份成员不能是同一设备、整盘与其中分区、同一份 loop 镜像及其设备等重叠输入。若需要一块盘上的两段，声明一个成员并用两个 `slice` 视图。经核实不重叠的兄弟分区可分列。所有设备都要满足[单盘条件](verification/OS01-source.md)，任一成员打开失败会释放之前的句柄。[多成员验证](verification/OS01-members.md)包括两个设备、两处分区及文件与设备组合。

## 配置与执行

下面展示两份普通文件的映射。第一份跳过前 4096 字节，然后取恰好 8 MiB。第二份取前 8 MiB，其中 4 KiB 已知不可读。输入文件和工作、输出目录须在隔离实验环境中准备。相对路径按启动进程的工作目录解释，规范化路径、文件身份与范围写入计划。

```json
{
  "members": [
    {"id":"d0","path":"disk0.img","read":{"offset":4096,"length":8388608}},
    {"id":"d1","path":"disk1.img","read":{"length":8388608},
     "gaps":[{"offset":16384,"length":4096}]}
  ],
  "views": [
    {"id":"array","kind":"stripe","inputs":["d0","d1"],"chunk":65536},
    {"id":"payload","kind":"slice","inputs":["array"],"offset":1048576,"length":15728640}
  ],
  "target":"payload"
}
```

```sh
dre plan --storage graph.json --work work --output out --driver ext4 > plan.json
dre run --plan plan.json --approve "$REVIEWED_PLAN_ID"
dre query --work work --job "$REVIEWED_PLAN_ID"
dre resume --plan plan.json --approve "$REVIEWED_PLAN_ID"
```

`--storage` 与 `--source` 二选一。只有 `plan` 读取配置文件，计划内嵌了规范化的完整映射。审阅后授权一次。按 ID 检查目录、各来源的身份、驱动版本、每层有序输入、映射参数、缺口与预算。复跑时再次计算目标摘要和缺失范围。图中声明的次序允许调整，`inputs` 内的次序关系到内容，变更后原批准失效。

| 位置 | 坐标与限制 |
| --- | --- |
| `members[]` | 每份文件单独给定 ID、角色、读取范围和缺口。`read`、`gaps` 使用文件内绝对字节。省略读取长度则到文件末尾。角色默认 `data`。成员名指向获准窗口的第零字节 |
| `missing_bytes` | 正长度代替路径和读取范围，例如 `{"id":"lost","missing_bytes":8388608}`。没有打开设备或制造全零内容。至少一个来源可用 |
| `nand` | [离线页采集](NAND.md)，带外区分离或交错，保留坏块与校验状态 |
| `ubi` | [逻辑擦除块](UBI.md)，按选择条件绑定一个卷。缺失的逻辑块不自动返回零 |
| `qcow2` | [离线虚拟盘](QCOW2.md)的来宾长度与子层在前的明确输入。父镜像单独核对 SHA-256。缺父只阻止依赖该层的范围 |
| `slice` | 一个输入，给出上层视图内的 `offset` 与正的 `length`，输出从零开始 |
| `linear` | 只按 `inputs` 顺序连接至少两段，允许长度不同。适用于已知顺序的分片 |
| `lvm2` | 以 PV ID、卷组记录和选择条件组装指定逻辑卷。[示例与限制](LVM.md) |
| `md` | 自动检查 Linux MD 元数据与槽位。支持的级别和约束见 [读卷说明](MD.md) |
| `stripe` | 按输入顺序交错，`chunk` 是单个成员的条带单元。512 字节至 64 MiB，按 512 字节对齐。至少两份等长输入，须包含整条带，不截断尾段 |
| `target` | 引用一个成员或映射名。可继续选分区、找卷、指定驱动。命令行 `--read` 与 `--gap` 在该目标的逻辑坐标上解释 |
| 候选 | `region` 是所在视图或文件的位置。`content[].offset` 相对候选。`source_id` 和 `physical` 表示实际成员与文件内绝对字节位置。缺失段没有可交付字节 |

配置图上限为 256 个成员、1024 个映射、4096 条边、32 层（含叶子）。未使用节点、重复 ID、同一节点重复输入、链接到同一文件、循环、溢出、非法范围或重叠缺口均拒绝。所有底层读取共用一个预算，跨成员读取和复跑不会得到额外配额。内容相同的独立副本不能据此证明冗余。手动条带映射不做多数投票。

## 接入 Go

- 完整作业使用 `dre.Plan`，传入 `dre.Request{Storage: &dre.Storage{...}}`。单镜像调用方式保留。授权前只检查路径和属性，构图不读盘面。
- 自己已持有受限读取视图的开发者可以调用 [layout.Compose](../pkg/layout/graph.go)。传入成员名到 `fsdriver.View` 的映射、`[]layout.Layer` 和目标名，返回目标与按依赖排序的描述。此接口不执行授权、导出或日志解析。
- 描述版本绑定上游版本、顺序和参数。实际内容沿只读接口向下请求，结果由下向上修正逻辑偏移，保留成员物理地址。每次请求仅展开相关条带。相同字节来自多个物理段时，只有**全部有序区间**一致才允许文件系统和格式报告共用交付。

## 文件系统要直接管理多个成员时

有些文件系统要自己读分配树，再决定从哪个设备读一段文件。还有些文件系统需要独立日志或元数据设备。此时用 `attachments` 单独传入视图。[Btrfs 多盘恢复](verification/BT-btrfs.md) 已在真实内核快照上验证。下例对应[双盘教学驱动](../examples/pairfs/pairfs.go)，只在通过 `dre.New` 注册该驱动的应用中使用。

```json
{
  "members": [
    {"id":"first-file","path":"a.img"},
    {"id":"disk-b","role":"payload","path":"b.img"}
  ],
  "views": [
    {"id":"secondary","kind":"slice","inputs":["disk-b"],"offset":5,"length":21}
  ],
  "target":"first-file",
  "attachments":[{"id":"second","role":"payload","view":"secondary"}]
}
```

1. 主目标作为 `data`，额外成员按 ID 排序。上例的 `second` 是驱动识别的成员名，`secondary` 是组合视图名，`disk-b` 是物理来源。角色声明表达用途，实际卷号、成员号和代次必须读盘核对。
2. `fsdriver.MultiDevice` 的 `ValidateMembers` 在计划阶段接收角色、长度和缺失标记，无读取能力。主目标的 `--read` 与 `--gap` 只作用于主目标。附加视图的范围由各自的物理授权与映射决定。默认要求各目标没有共同输入。基础逻辑卷通过下述两步核对后，可以共用一组物理卷。
3. `Probe` 和 `Open` 获取受限的 `fsdriver.Volume`。用 `Member(id)` 或 `Members()` 查设备，不凭列表顺序认定槽位。直接声明缺失的附加成员保留长度且 `View == nil`。局部缺口仍由该成员的 View 返回。驱动在每个文件区间注明成员与该成员内的偏移。
4. 主视图和附加视图分别计入内容摘要，共用作业物理读取上限。报告的 `attachments[].gaps` 以附加视图起点为基准，不合入主视图的 `summary.gaps`。缺失或发生读错可使整份作业为 `partial`，已核实的其他段仍可交付。
5. 目前仅显式支持这一接口的驱动可以接受独立成员。与雕刻、分区选择和找卷混用会在计划时拒绝。[ext4 外部日志](verification/M3-extjournal.md) 额外接受一个角色为 `ext4-journal` 的成员，内联正文和数据区位置按实际来源分别记录。[XFS 外部日志](verification/M3-xfs-devices.md) 使用 `xfs-log`，要求由文件系统驱动核实日志身份和链的连续性。传统 XFS 实时区使用 `xfs-rt`，可另加一个 `xfs-log`。实时区配对由调用方指定，等大错误成员不能仅靠块数排除。持有独立的采集清单时可用 [`--member-sha256`](MEMBER_CHECKS.md) 核对。请查 `dre capabilities --details` 的 `multi_device` 及相应驱动说明。

### 数据卷与附加卷使用同一组 PV

下面的 `storage.json` 对应 [S25b 样本](verification/M4-graph.md)。两份普通文件是一个 MD RAID1 的成员。其 84 MiB 阵列承载一个 PV。数据和外部日志分别占用 64、16 MiB 的两个 LV。所有长度均为字节，实际使用请按本次输入填写。直接读一个 PV 时，只保留一个 `members` 项，把两个 LV 的 `inputs` 都改为该成员 ID，并移除阵列层。

```json
{
  "members": [
    {"id":"east","path":"east.img"},
    {"id":"west","path":"west.img"}
  ],
  "views": [
    {"id":"array","kind":"md","inputs":["east","west"],"length":88080384},
    {"id":"body","kind":"lvm2","inputs":["array"],"length":67108864,"lvm":{"lv":"source"}},
    {"id":"log","kind":"lvm2","inputs":["array"],"length":16777216,"lvm":{"lv":"archive"}}
  ],
  "target":"body",
  "attachments":[{"id":"wal","role":"ext4-journal","view":"log"}]
}
```

1. 生成计划时，[检查图的声明](../internal/layout/graph/siblings.go)。两个根都必须直接选择不同名字的 LV，指定完整长度，使用相同的输入集合。若指定了卷组、序号、元数据摘要或 LV 身份，不能互相冲突。每个上游只接受独立普通输入，或这些输入直接组成的 MD。硬链接别名、绕路切片、混用备份和重复父设备都拒绝。此时只检查文件身份与连接关系，不读取卷内容。计划标记 `lvm-siblings/1`。含 MD 的此类计划再加 `lvm-md-rows/1` 和 `lvm-md-stripes/1`，此前的计划和索引须重建。
2. 授权后，[验证实际映射](../internal/layout/lvm2/separate.go)。MD 可用静态 RAID1、[完整 RAID0 或具有足够副本的 RAID10](verification/IT02-replay-stripes.md)，或经[完整校验行隔离](verification/IT02-replay-raid.md)验证的静态 RAID5、RAID6。后两者按阵列逻辑零点及所有数据槽位计算行宽，每一列的起止均要对齐。每个 PV 必须唯一落到一个输入。所有选择必须来自同一份已提交、一致且无冲突的卷组，盘面清单摘要及解析后的整组信息一致。只接受可见、完整的线性或条带段。把每列换算到 PV 上的半开字节区间，按来源排序并拒绝重叠。通过后，驱动才能得到对应的 `Member`。
3. 主卷上禁止读取的范围仍然生效。文件系统驱动继续核对设备身份和版本。UUID 相同无法证明两份镜像取自同一时点。需要保存同批次采集证据。换盘或换日志后应重建计划和索引，原报告可离线查询。

这项例外不含共享的快照源、精简池、其他 RAID 级别、任意切片或重复声明同一路径。这些布局单独作为输入的支持程度见 [LVM2](verification/M4-lvm.md) 和 [Linux MD](MD.md)。

[实验、反例和未覆盖项](verification/M4-graph.md)

## 从 Go 直接组装并查询某一段

对于已经由宿主绑定身份、版本、可读范围与预算的只读成员，可导入 [pkg/layout](../pkg/layout/graph.go) 和 [pkg/fsdriver](../pkg/fsdriver/driver.go)。参考[可运行示例](../examples/trace/trace_test.go)和[跨层测试程序](../test/traceprobe/main.go)。

1. `layout.Compose` 只进行静态映射，支持切片、线性和等宽条带。`layout.OpenGraph(ctx, inputs, layers, target)` 先做全图结构检查，再读取声明的 MD、LVM2 和快照元数据。两者都只接收已授权视图，调用方负责物理限流及持续验证。需要文件身份绑定、计划审批和断点时使用 `pkg/dre`。
2. 返回的 `Graph.Target` 可直接读取。`Layers` 按依赖顺序排列，`Views` 含各层实际起点、长度与版本，`MD` 和 `LVM` 保留组装依据。只在最外层允许省略阵列或卷长，中间层要求准确声明。预检不读介质，元数据和实际声明不符的错误在读盘核对时报告。
3. `layout.Trace(ctx, graph.Target, span)` 会实际读取请求的逻辑区间，包括其依赖的副本或校验字节。返回 `Coverage.Evidence` 的完整分段，范围内的正常数据、已知零、重建、缺失与推测都保留。`Fallback` 包含在 `Direct` 内，`Conflict` 包含在 `Missing` 内。作业全卷摘要仅保存有限的异常样本，完整区间查询可在其后补做。
4. 从各段的 `mapping` 沿 `next` 查看目标偏移、父视图、父偏移和表项。重建时展开 `derivation.inputs` 核对槽位、角色、各自的映射及物理范围。RAID5/6 的 `derivation.stripe` 给出阵列内逻辑起点、从零计的条带行、数据列数和单列块长。逻辑地址按组装时的阵列坐标记录，后续分区和文件重定位不更改它。
5. 一次最多返回 32,768 个连续证据段、65,536 条贡献引用。来源输入仍须限制总读取量。遇到预算不足、取消、畸形回调或丢失回调会返回错误，调用方不能当成完整结果使用。普通缺口由显式状态返回。请按物理读预算拆小查询窗口。
