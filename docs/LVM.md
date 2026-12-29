# LVM2 卷组检查与恢复

[按路径核对多个 LVM2 任务](verification/SN02-lvm.md)可查看快照交付数量与存储来源。

## 从已有物理卷镜像开始

需要已授权的静态可读镜像、作业目录和独立输出目录。镜像应从物理卷起点开始。[按已提交版本选择逻辑卷](verification/MP01-lvm-compose.md)可用 `dre compose --plan … --vg-digest … --lv …` 生成恢复清单，固定物理卷观察、卷组文本、逻辑卷标识及尺寸。对整盘镜像可先用 [`--inspect-lvm --member-partitions`](verification/MP01-lvm-partitions.md) 定位完整分区，也可在[组合图](STORAGE.md)中直接选择已知的成员区间。引擎只读指定范围，不激活卷组，不执行镜像内的命令，也不按元数据里的设备路径寻找输入。

将下面的清单保存为 `pvs.json`，用自己的镜像文件名替换示例路径。未提供的物理卷由元数据中的 PV 标识记录为缺失。输入 ID 和排列顺序都不决定 PV 身份。

```json
{
  "members": [
    {"id":"east","path":"east.img"},
    {"id":"west","path":"west.img"}
  ]
}
```

在隔离环境使用 `dre plan --storage pvs.json --work work --output out --inspect-lvm >plan.json`。单个物理卷也可使用 `--source`。检查计划后用 `dre run --plan plan.json --approve PLAN_ID` 一次授权，用 `dre query --work work --job PLAN_ID` 读取完整结果。重新读取时身份和观测必须一致。检查模式不扫描文件正文。

- 默认读取每个输入最初四个 512 字节扇区，在有效标签指向的区域校验元数据头、提交和预提交文本。支持尾部第二个元数据区和跨界回绕。每份文本最多 4 MiB。所有元数据头、记录及历史搜索累计读取上限 64 MiB，作业物理读取预算另行限制。
- 需要搜索失去引用的旧配置时在计划中加入 `--lvm-history`。仅对通过头部检查、单区不超过 16 MiB 的元数据区域读取环形记录。没有随附校验的历史文本标记为 `unverified`。它能提供过去的布局线索，不能证明旧数据仍然存在。
- 如有独立保存的卷组配置文件，将它作为普通成员加入清单，例如 `{"id":"saved","path":"volume.conf"}`，在同一计划上附加 `--lvm-backup saved`。只接受声明的视图 ID，按 LVM 文本格式解析。离线配置保留为 `external`，与已提交版本分开核对。此选项不会写回或修复标签。

## 如何读检查结果

1. `lvm.inputs` 给出 PV 标识、物理大小、数据区和每个元数据区的地址。`copies` 保留记录种类、文本摘要、卷组标识、序号和可疑原因。回绕记录保留两段实际位置。
2. `lvm.groups` 按卷组 UUID、序号、文本摘要区分不同版本。同名不同 UUID 保留两组。同 UUID 多个已提交版本保留分歧。同序号不同内容也不混用。每一份成员只按 PV ID 和经过核验的几何绑定。
3. `committed_by` 列出直接支持该文本的输入。`physical_volumes` 给出经过核对的成员或缺失原因，`logical_volumes` 列出大小、可见性和段。地址和长度按字节报告，`start_extent` 和 `extents` 使用物理区段个数，换算大小见 `extent_bytes`。
4. `consistent` 表示已观察到的元数据一致。`degraded` 有不完整或不可用的依赖，`ambiguous` 有冲突，`observation` 为不具备提交依据的记录。报告中的 `partial` 可以来自历史候选或一份损坏的备份。不能据此认定某个文件已丢失。
5. [Go 接口](../pkg/layout/lvm.go) `layout.InspectLVM` 接收已授权的零基视图与 `LVMInspectOptions`，共享命令行的解析和判断。输入即使缺少元数据副本，仍需要有唯一标签和与所选版本相符的数据范围。

依据包括 [LVM2 物理卷格式](https://github.com/lvmteam/lvm2/blob/main/lib/format_text/layout.h)、[元数据提交与回绕规则](https://github.com/lvmteam/lvm2/blob/main/lib/format_text/format-text.c)、[条带格式](https://github.com/lvmteam/lvm2/blob/main/lib/striped/striped.c) 和 [pvck 的只读检查选项](https://man7.org/linux/man-pages/man8/pvck.8.html)。参见[合成介质验证记录](verification/M4-lvm.md)。

## 选择基础逻辑卷

先核对 `--inspect-lvm` 的可用版本。已知输入和逻辑卷名时，下面一份 `logical.json` 即可完成检查及恢复，授权前不会探测标签。示例中的 `home` 为逻辑卷名。

```json
{
  "members": [
    {"id":"east","path":"east.img"},
    {"id":"west","path":"west.img"}
  ],
  "views": [
    {"id":"selected","kind":"lvm2","inputs":["west","east"],"lvm":{"lv":"home"}}
  ],
  "target":"selected"
}
```

执行 `dre plan --storage logical.json --work work --output out --driver ext4 >plan.json` 后按同一流程确认。逻辑卷内若有分区表可使用 `--layout` 或 `--partition 1`。库调用方用 `layout.OpenLVM` 获得零基只读视图及组装证据。

- 必需字段 `lvm.lv` 是可见逻辑卷名。可额外给出 `vg` 和 `lv_id`，两者使用检查结果中的带连字符标识。`sequence` 为非零提交序号。`digest` 为检查结果中精确元数据文本的 SHA-256 小写十六进制值，需要同时指定 `vg`。
- 多个卷组须明确卷组 ID。同一卷组出现不同提交时，自动选择停止。要核对指定版本，应明确指定 `vg`、`sequence` 和 `digest`，报告将标记 `pinned`。只给序号不能消除歧义。与该版本明确冲突的成员不提供数据。
- 若使用已核实的离线备份，将备份文件作为一个普通成员加入 `inputs`，并在 `lvm` 内以 `backup` 指定这个成员 ID。必须同步提供 `vg`、`sequence` 和该备份的 `digest`。标签、物理范围和现有提交仍须核对。结果标为 `external`，应另行核实正文。未引用历史和预提交文本没有直接恢复入口。
- 最外层可以省略 `length`。预授权使用成员长度之和作为上限，排除离线配置。识别成功后自动收窄。若成员缺失导致上限不足、用作中间层或附带独立设备，须提供完整的逻辑字节长度。实际长度不符时停下。
- `lvm_assemblies` 保留选中卷组、版本、逻辑卷、输入关系与观测摘要。条带数量为 1 的 `striped` 段按线性处理，多列按独立条带大小轮转。缺失 PV 仅影响依赖它的部分。显式 `zero` 与 `error` 分别报告逻辑零和不可读。自管 RAID、缓存等未实现的段保留缺口，不能借用隐藏后端填补。无可读段时拒绝组装。

## 分别提取原卷和传统快照

例如 `base` 有名为 `prior` 的快照，选择 `"lvm":{"lv":"prior"}` 扫描旧视图，选择 `"lvm":{"lv":"base"}` 扫描当前视图。使用各自的计划和独立输出目录。不要直接扫描隐藏关系卷或将写时复制区当文件系统。快照的逻辑长度取自关系记录，可以大于保存变化块的区域。超过预授权上限时先在视图中声明准确的 `length`。

- 只解释静态、有效、持久化的 v1 例外表。区块为 4 KiB 至 16 MiB 的二次幂，例外上限为 1,048,576 条。原卷和写时复制区可用常规线性或条带段。异常标志、合并中、依赖冲突、表区缺失、重复项、未终止、指向保留区或越界都会阻止交付这个快照。
- 映射表完整后，已变化块按例外项读取旧内容，其余区间回读原卷。写时复制区有读错时相应旧内容保留缺口。表项自身没有逐项校验，结构检查仍可能遗漏静默损坏。需要独立原件或上层校验验证内容。
- `lvm_assemblies[].snapshot` 给出来源、块长、表区数、例外数及表摘要。`snapshot-cow` 记录表项字节地址和数据地址，`snapshot-origin` 记录回读位置。若下面是阵列，成员或重建贡献继续保留。`storage_version` 标识存储分支，文件系统内部的树、快照和日志代次仍有自己的字段。

参考 [内核快照语义](https://docs.kernel.org/admin-guide/device-mapper/snapshot.html)、[持久例外表布局](https://github.com/torvalds/linux/blob/master/drivers/md/dm-snap-persistent.c) 与 [LVM2 快照关系](https://github.com/lvmteam/lvm2/blob/main/lib/snapshot/snapshot.c)。

## 选择精简卷或精简快照

在前面的 `logical.json` 中把 `lvm.lv` 改成目标精简卷或快照的名字。命令、目录限制和一次授权方式保持一致。要检查快照中当时可见的文件，加 `--include-live`。要做历史删除恢复，可以只选对应文件系统驱动。每个分支使用自己的计划与输出目录。精简卷的虚拟大小可能超过所有输入文件总长，此时在视图中显式指定精确的 `length`。

1. 元数据和数据都从声明的 PV 和卷组段定位。只读取静态且通过结构检查的 dm-thin v2 主超级块和已提交的树。检查池事务、设备创建事务、逻辑时钟、设备号、根地址、区块计数和校验。设备详情和设备到根的索引只查目标路径。不同快照可以共享页，不能沿着 `origin` 去另一个设备查缺失的正文。
2. `lvm_assemblies[].thin` 包含设备与父子关系、所选设备映射根、分配单元、映射条数、未知区间大小和实际读取元数据的摘要。`pool_time`、`creation_time`、`snapshot_time` 都是池内计数。不能据此推出文件修改时间。`capture_consistency: unverified` 表示数据卷与元数据卷的同步采集仍需外部证据。事务和 CRC 能拒绝一些错配，无法证明所有正文都来自同一采集时点。
3. 先按下表判断当前卷读值，再判断是否能用于历史文件。`storage_version` 包含所选卷和映射依据。同一卷底层正文变化另由输入身份和逻辑卷指纹核实。无法验证的缺页只影响对应键域。根页失效、计数冲突、活跃合并或者未提交的池变更会阻止组装。

| `mapping.kind` | 当前卷 | 恢复删除前的正文 |
| --- | --- | --- |
| `thin-data` | 从目标设备映射表和数据分配位图定位，保存表项字节地址和数据偏移 | 交由文件系统判断分配复用与版本。可读不证明真实 |
| `thin-unverified` | 数据块已空闲或分配依据缺失，保留缺口 | 保留缺口 |
| `thin-unknown` | 映射页丢失或校验错误，不能确认是否有映射 | 保留缺口 |
| `thin-external` | 仅确认未映射且位于外部原卷长度内时才回读。原卷相应区域不可读则保留缺口 | 仅反映当前卷语义，不能替代已删除的历史块 |
| `thin-zero` | 确认未映射，且无外部原卷或已超出其范围，逻辑读值为零 | 不能将丢弃后的零值作为原文件内容 |

**限制。** 支持常规线性和条带后端。块长须在 64 KiB 和 1 GiB 之间且为 64 KiB 的整数倍。每台设备的遍历限 16 层，合计最多尝试 65,536 个 4 KiB 元数据页、1,048,576 段和 16,384 张相关分配位图。超限中止，不将剩余范围推断为空闲。只判断分配位图中的非零占用，未核实溢出引用的精确计数。未实现保留元数据快照、失效池重建、旧根考古或在线事务重放。

参考 [内核精简卷](https://docs.kernel.org/admin-guide/device-mapper/thin-provisioning.html)、[设备与映射记录](https://github.com/torvalds/linux/blob/master/drivers/md/dm-thin-metadata.c)、[LVM2 卷关系](https://github.com/lvmteam/lvm2/blob/main/lib/thin/thin.c)、[校验域](https://github.com/jthornber/thin-provisioning-tools/blob/main/src/checksum.rs)和[分配位图](https://github.com/jthornber/thin-provisioning-tools/blob/main/src/pdata/space_map/common.rs)。[验证记录](verification/M4-lvm.md)包含坏页、数据错配和四个分支的对照。
