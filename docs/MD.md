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

## 怎么看报告

- `md.inputs` 按 ID 记录元数据窗口。状态包含未命中、不可读、校验不符、已识别与多套元数据冲突。`record.number` 为设备编号，`record.slot` 为布局槽位，二者可以不同。`record.data` 给出该成员上可用数据段的起点和长度。事件号、创建标识和清洁状态分开记录。
- `md.arrays` 按阵列 UUID 分组。同一组里按最近事件核对代次、成员表、块大小、几何与角色。`members` 按槽位列出输入 ID，空串表示没有可采信的成员。`excluded` 列出已排除项。一个输入中出现多个有效超级块、克隆盘、同槽位或同事件几何冲突时保留歧义。数组中即使有可读槽位，也须检查整组 `status` 与 `issues`。
- `consistent` 只表达检查到的元数据相符。`degraded` 有缺盘、旧盘或状态风险。`ambiguous` 需要区分冲突方案。`unsupported` 存在未处理特性或没有有效工作成员。无有效阵列时报告 `unrecognized`。仅凭事件号、文件头或读取成功不能证明正文和校验数据相符。
- 检查普通大镜像时，每个输入最多读取四个 4096 字节窗口。传统小端 0.90 取 64 KiB 整数边界前的预留区，1.0 取尾部对齐位置，1.1 和 1.2 分别从 0 和 4096 字节处检查。输入不足、被遮挡或数据几何不能证明时不填补缺失字段。

结构依据包括 [Linux MD 接口](https://docs.kernel.org/admin-guide/md.html)、[内核盘面定义](https://github.com/torvalds/linux/blob/master/include/uapi/linux/raid/md_p.h)、[内核加载规则](https://github.com/torvalds/linux/blob/master/drivers/md/md.c) 和 [mdadm 的检查选项](https://man7.org/linux/man-pages/man8/mdadm.8.html)。本项目只用 Go 实现读取。mdadm 用作实验中的独立比对程序。

详见[成员检查验收与限制](verification/M4-md.md)。
