# LVM2 卷组检查与恢复

## 从已有物理卷镜像开始

需要已授权的静态可读镜像、作业目录和独立输出目录。镜像应从物理卷起点开始。整盘镜像可先在[组合图](STORAGE.md)中切出成员区间。引擎只读指定范围，不激活卷组，不执行镜像内的命令，也不按元数据里的设备路径寻找输入。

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
