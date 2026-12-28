# ET08h · ext4 指定 inode 的只读检查

运维人员有一个编号，希望判断卷布局是否支持这个编号、位图是空闲还是在用、记录能否通过校验。用一次独立的元数据授权可完成这组判断。它不会遍历文件内容，不会生成恢复文件或可直接交付的候选。

## 调用

在可读的离线镜像上选择以下任一计划，工作目录预先建好且独立于源。第二个计划不读取已分配记录的字段。确实需要这些字段时，明确加 `--include-live` 重新规划。

```sh
dre plan --source disk.img --work work --driver ext4 --inspect-geometry
dre plan --source disk.img --work work --driver ext4 --inspect-inode 14 --inspect-inode 27 > plan.json
dre run --plan plan.json --approve "$PLAN_ID"
dre query --work work --job "$PLAN_ID"
```

核对计划后将 `PLAN_ID` 设为计划中的 `id`。可重复指定 1 到 128 个不同的正整数，按升序绑定计划。编号计划自动返回几何。`--inspect-geometry` 单用时只读卷头，不宣称已查表。此模式没有 `--output`。`query` 只读取已保存的报告，`resume` 重新核对源和逐项观察结果。`diagnose` 可判定为检查作业，内容交付的 `verify` 不适用。

Go 调用使用 `dre.Request.InspectGeometry`、`InspectInodes` 和 `IncludeLive`，结果在 `Report.Inodes`。接入说明见[开发指南](../DRIVER_GUIDE.md)。算法标记 `+inode-inspection/1` 只进入此类计划。

## 结果与解释

- `inode_inspection.geometry` 包含卷头区间、块和记录大小、各组数量与表项长度。`table_layout` 的 `not_requested` 表示尚未读取描述符表。卷头、描述符、位图和记录各自记录校验状态，`not_stored` 不能当作 `passed`。主卷头不可用时不给出猜测位置。
- `observations` 每个编号一行。位置相对所选卷的起点。先检查表、位图和备份区的占用，再查相应位。表不可用、有冲突或描述符损坏时不继续读记录。记录头部独立损坏时可保留其他编号。额度耗尽、取消和来源变化不能降级成普通局部故障。
- `reserved` 为保留对象，`uninitialized` 为未初始化位图组，`unused` 为空闲且全零，`live_not_requested` 表示位图在用但没有读取字段的授权。即使允许读在用对象，也不会导出系统文件内容。`observed` 表示记录通过本次结构与分配一致性检查。分配空闲、链接数为零和非零 `dtime_raw` 是线索，孤儿链也可能复用此字段，不能据此断定具体删除时间。
- 本轮只解释 Linux 记录布局的普通文件和目录。卷头的创建系统不是 Linux 时，仅报告卷几何，3 种其他创建标识都不读记录。符号链接、加密或属性专用记录不返回字段。不读取正文、扩展属性值或块映射目标。不把低位时间和块数当作换算后的值。工作区可能包含卷标识、对象大小和时间，请按原始数据的访问范围管理。
- 结果结构校验核对分组、区间、位号、记录步长、状态、授权和布局一致性。离线检查无法独立证明实际盘上所有字节或工作区真实性。依赖新鲜来源时须重新读取，同一授权到期后不能拿旧报告替代。

## 指定 Linux 服务器的合成对照

[检查脚本](../../test/inodes.py) 覆盖 1、2、4 KiB 块，256 和 512 字节记录，有无元数据校验。9 卷的几何计划每卷读取 2,048 字节，包括探测和复核。未计入单独启用的整成员摘要读取。

| 验收 | 结果 |
| --- | --- |
| 9 卷逐项检查 | 99 条，其中 18 条对应已删文件。与旧解码工具分开运行，核对记录和描述符位置、5 个几何量、校验状态、模式、长度、链接、块数低位、标志和代次 |
| 在用授权开关 | 汇总读取 76,608 与 48,960 字节。相差的 27,648 字节等于 81 条已分配记录的总长。两组交付数与写出量均为 0 |
| 状态与授权 | 33 个非法计划、2 次错误授权、14 份重算摘要的错误状态均拒绝。128 个编号可用，刚好够读和差 1 字节分开检验 |
| 局部与上层失效 | 12 个坏记录保留独立邻居，含两种重算校验的错误扩展长度。另有 6 个位图、描述符、卷头缺字节或篡改样本，不输出缺失依据之下的字段 |
| 来源 | 513 字节偏移、四成员条带、MBR 和 GPT 的记录结果与直接读取相符，错误成员摘要被拒绝 |

日常回归只用合成镜像、生成清单和原始字段。额外设置 `DRE_INODE_REFERENCE` 可在有权使用旧工具的隔离环境中加跑旧工具 JSON 对照。旧程序和镜像不随仓库发布。E07 仍属部分验证，后续对照扩展时间、计量、失效槽与人工定位。未检验真实损坏盘恢复率或其他系统的原生设备入口。

格式依据见 Linux 文档的 [inode 布局](https://docs.kernel.org/filesystems/ext4/inodes.html)、[组描述符](https://docs.kernel.org/filesystems/ext4/group_descr.html)、[位图](https://docs.kernel.org/filesystems/ext4/bitmaps.html) 和[校验范围](https://docs.kernel.org/filesystems/ext4/checksums.html)。
