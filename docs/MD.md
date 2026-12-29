# Linux MD 成员识别

## 仅检查成员

`--inspect-md` 在授权后只读约定位置的元数据。它不会创建内核阵列、调用组装命令、写回超级块、扫描正文或交付文件。用 `dre query` 取完整报告。

```json
{
  "members": [
    {"id":"c","path":"image-c.bin"},
    {"id":"a","path":"image-a.bin"},
    {"id":"b","path":"image-b.bin"}
  ]
}
```

```sh
dre plan --inspect-md --storage members.json --work work --output out > plan.json
dre run --plan plan.json --approve "$REVIEWED_PLAN_ID"
dre query --work work --job "$REVIEWED_PLAN_ID"
```

也可单独检查 `--source IMAGE`，或用[成员的 read 与 gaps](STORAGE.md) 指定磁盘镜像里确切的成员分区。每个成员的元数据位置均相对获准视图的零点。仅提供成员清单时，会按名称选择可读取的主输入作为作业入口。这个顺序与阵列槽位无关。多层输入需明确主目标与关联视图。Go 应用可直接向 [layout.InspectMD](../pkg/layout/md.go) 传入已授权的零基视图。

若缺盘但成员记录一致，先在检查结果中核对每个槽位，再按[降级阵列选择](verification/MP01-md-missing.md)使用 `--missing-slot`。默认选择要求完整阵列，无法验证完整覆盖时仍可按下文手工创建部分恢复计划。

若已按成员指定路径和范围，可在检查完成后[直接生成阵列配置](verification/MP01-md-direct.md)。先用 `dre compose --plan inspection.json --list` 查看阵列。核对后用 `--array` 指定 UUID，保留每个成员原有的物理起点和缺口。

若输入是整盘镜像，可加 [`--member-partitions`](verification/MP01-md-partitions.md) 列出分区位置、标识冲突与完整成员。分区表冲突或分区不完整时不会自动使用。核对后可按 UUID 用 [`dre compose`](verification/MP01-md-compose.md) 生成切片和阵列配置，再创建下一份计划。可重复 `--array` 选中多个独立阵列，供 LVM 检查。`inputs_sha256` 在实际组合时核对所选成员的探测记录。

## 怎么看报告

- `md.inputs` 按 ID 记录元数据窗口。状态包含未命中、不可读、校验不符、已识别与多套元数据冲突。`record.number` 为设备编号，`record.slot` 为布局槽位，二者可以不同。`record.data` 给出该成员上可用数据段的起点和长度。事件号、创建标识和清洁状态分开记录。
- `md.arrays` 按阵列 UUID 分组。同一组里按最近事件核对代次、成员表、块大小、几何与角色。`members` 按槽位列出输入 ID，空串表示没有可采信的成员。`excluded` 列出已排除项。一个输入中出现多个有效超级块、克隆盘、同槽位或同事件几何冲突时保留歧义。数组中即使有可读槽位，也须检查整组 `status` 与 `issues`。
- `consistent` 只表达检查到的元数据相符。`degraded` 有缺盘、旧盘或状态风险。`ambiguous` 需要区分冲突方案。`unsupported` 存在未处理特性或没有有效工作成员。无有效阵列时报告 `unrecognized`。仅凭事件号、文件头或读取成功不能证明正文和校验数据相符。
- 检查普通大镜像时，每个输入最多读取四个 4096 字节窗口。传统小端 0.90 取 64 KiB 整数边界前的预留区，1.0 取尾部对齐位置，1.1 和 1.2 分别从 0 和 4096 字节处检查。输入不足、被遮挡或数据几何不能证明时不填补缺失字段。

结构依据包括 [Linux MD 接口](https://docs.kernel.org/admin-guide/md.html)、[内核盘面定义](https://github.com/torvalds/linux/blob/master/include/uapi/linux/raid/md_p.h)、[内核加载规则](https://github.com/torvalds/linux/blob/master/drivers/md/md.c) 和 [mdadm 的检查选项](https://man7.org/linux/man-pages/man8/mdadm.8.html)。本项目只用 Go 实现读取。mdadm 用作实验中的独立比对程序。

详见[成员检查验收与限制](verification/M4-md.md)。

## 读取已经确定的 MD 逻辑卷

将 `md` 作为组合图的一层。下例把两份镜像交给 MD 解析器。清单顺序不会决定槽位。DRE 从超级块核对阵列、计数、成员和数据范围。在隔离环境中使用常规 `dre plan --storage array.json --work work --output out --driver ext4` 生成计划，可加 `--partition 1` 选取重组后的第一个分区。用同一批准 ID 运行和续跑。

```json
{
  "members":[{"id":"left","path":"left.img"},{"id":"right","path":"right.img"}],
  "views":[{"id":"volume","kind":"md","inputs":["right","left"]}],
  "target":"volume"
}
```

- 以 MD 为最终目标时可省略 `length`。规划时 `md-ceiling` 是输入长度加总或已声明的成员容量之和，只代表上限。授权后识别卷并收窄。中间 MD 层、带独立附加设备的 MD 层须给出准确 `length`。明确长度不符或跨越实际卷尾时停止。实际尺寸和盘序记录在 `assemblies`。
- 如果已知阵列身份，可在该层加入 `"md":{"array":"11223344556677889abcdef0fedcba98","events":37}`。阵列号为去掉分隔符的小写十六进制值。非零事件号须相符。同一批输入里存在多套阵列时须明确分组或限定阵列号。参数不会覆盖超级块判断。
- **RAID0** 按扇区与条带单元计算区间，容量不等时依据 [Linux 的条带区规则](https://github.com/torvalds/linux/blob/master/drivers/md/raid0.c) 处理两种多区布局。无法区分布局时停止。缺盘时用 `"md":{"member_bytes":[8388608,8388608,8388608]}` 给出按槽位排列的有效条带容量，完整成员须符合。只有缺失成员承载的字节标缺，其他成员不移位。
- **RAID1** 逐段核对同代可用副本。一个来源有缺口时用另一个当前副本，保留参与来源。内容不一致的字节标为争议。没有可采信的先后关系时不做多数表决。
- **RAID5、RAID6** 支持原生 MD 超级块中下文列出的布局。重建字节单列为 `rebuilt`。每个重建段保留计算方式、来源槽位、角色、物理位置和缺失原因。
- **RAID10** 根据 [内核的副本计算](https://github.com/torvalds/linux/blob/master/drivers/md/raid10.c) 支持 near、far、offset，常规排列和固定分组。每个区间使用 RAID1 的同代副本核对规则。仅凭缺盘数量无法判断损失。条带单元须为 4 KiB 至 64 MiB 的二次幂。拒绝已废弃的分组编号 1、未知标志和 near 同时跨越交错行或分组边界的不明确组合。
- `coverage` 对授权目标或所选分区逐字节计一次。`direct` 含 `fallback`，`missing` 含 `conflict`。独立于实际物理读取量和文件交付统计。异常证据最多内联 1024 段、8192 个来源引用，截断会设置 `truncated`，计数继续。每个候选的 `content` 独立记录实际交付依据。
- [Go 接口](../pkg/layout/md.go) `layout.OpenMD` 返回受限视图及组装记录。调用者负责来源稳定和授权。多层冗余尚不能完整展开依赖树时拒绝嵌套，避免遗漏底层依据。

## 校验重建的适用条件

- RAID5 的布局号为 0 至 5。RAID6 的布局号为 0 至 5、8 至 10、16 至 20。参见 [Linux 的条带映射](https://github.com/torvalds/linux/blob/master/drivers/md/raid5.c) 和 [mdadm 的布局定义](https://github.com/md-raid-utilities/mdadm/blob/main/mdadm.h)。8 至 10 仅支持 MD 中的对应排布。外部 DDF 或 IMSM 容器需要独立的元数据解析器。
- 逐条带对齐所有成员的局部读错区间，分别处理每一段。已同步的清洁阵列可以用 P、Q、P 和 Q 联合计算缺失数据，对应 `raid-p`、`raid-q` 和 `raid-pq`。缺一数据且两路校验均可读时要求两种算法得到相同内容，标为 `raid-pq-checked`。
- 未同步时保留能定位的直读内容，停用校验重建。故障多于校验能力时仍保留可直接读取的数据。校验矛盾时无法仅凭这些字节判定哪块盘出错，同一列受影响的数据字节全部标为冲突。其他位置仍可读取。
- 如果剩余信息仅够解出缺失字节，就没有多余的校验等式来发现其他静默错误。重建成功不保证属于目标版本。须结合文件系统和文件级证据进一步判定。

## 同步与重排中断

同一份静态镜像集上，应区分两种进度。[MD 1.x 盘面定义](https://github.com/torvalds/linux/blob/master/include/uapi/linux/raid/md_p.h) 分别记载成员数据区内的同步位置和阵列逻辑地址空间内的重排位置。报告统一用字节表示。

- **成员同步**。有可信同步前缀的同代成员只在 `recovered_prefix` 以内参与副本选择和校验。超过前缀的请求在边界处分开，后缀按不可用处理。旧事件、无效偏移、替换盘、依赖未解释位图的同步盘不提供此前缀。
- **布局重排**。当前处理原生 1.x 的 RAID5 内部、RAID6 内部重排。核对旧、新槽位数、布局、条带单元、正反方向与每个设备的数据起点。按 [Linux 的重排进度和安全边界](https://github.com/torvalds/linux/blob/master/drivers/md/raid5.c) 区分两侧，收窄到两套布局共同覆盖的空间。扩容不提前暴露新增尾部。
- `assemblies[].reshape_regions` 的 `previous` 和 `new` 标记两种地址解释。各成员记录的进度不同时，夹在其间的区间以及边界处不能确认的半条带标为 `uncertain`，从覆盖统计和文件正文同时扣除。若明确两侧在同一个成员上重叠，拒绝组装。在重排期间只保留能定位的直读字节，停用校验重算。
- 元数据缺少重排进度、同事件几何冲突、跨 RAID 级别转换、其他级别重排，以及需要单独重排备份文件的情形尚不能据此还原。处理的是静态镜像的可见检查点，无法判断未持久化的内存进度。
