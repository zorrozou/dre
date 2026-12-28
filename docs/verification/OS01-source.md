# OS01d　Linux 块设备单源恢复

`dre capabilities` 的 `sources` 含 `linux-block` 时，可以在隔离实验里显式选择离线、内核只读的整盘或分区。普通镜像仍用 `--source`，它会拒绝设备节点。设备后端与现有驱动使用同一套纯 Go 读取、物理映射、缺口处理和交付逻辑。

## 先看计划

以下变量表示已有的、获准读取的临时只读测试节点和独立的实验目录。计划文件也应保存在源之外。不要使用正在挂载、可写或仍在变化的盘。

```sh
dre capabilities
dre plan --device "$node" --driver gzip --work "$work" --output "$out" > "$plan"
```

核对源路径、`origin.block` 的母盘与分区、容量、字节范围、扇区、工作与输出目录，以及扫描和交付预算。计划只获取元数据，未打开源设备。可以用 `--read START:LENGTH` 限定范围，或在完整磁盘上用 `--partition N` 指定分区。解析分区表时自动使用内核逻辑扇区，拒绝冲突的 `--sector-size`。

只在批准具体的计划 ID 后执行。续跑使用相同的计划与批准值。设备已重新挂接、启动会话已变或目录已变时应重新评估并生成新计划。

```sh
dre run --plan "$plan" --approve "$approved_id"
dre query --work "$work" --job "$approved_id" --stats
dre resume --plan "$plan" --approve "$approved_id"
```

Go 调用方使用 `dre.Sources()` 查询编译支持情况，使用 `dre.Request{Source: node, Device: true, Work: work, Output: out, Drivers: []string{"gzip"}}` 生成计划。计划 ID 绑定本次请求，操作者身份与操作系统权限仍由调用方管理。

## 从计划到交付

- `policy.PlanWith` 取得[设备身份](OS01-linux.md)及[存储隔离摘要](OS01-placement.md)，把源模式、`+linux-block/1`、物理范围和目录身份计入计划。
- `engine.executeJob` 先验证批准值并重建计划，再[独占只读打开](OS01-read.md)。启动作业之前复核句柄与两处目录。已占用、不可读、可写及未知落点均不退回普通镜像模式。
- 进度、交付与失败记录写入前复核设备和隔离约束。工作目录或输出目录即使换成同名新目录也不能沿用原授权。源不可用时，离线查询和 `verify` 仍可使用已提交的任务和交付件。

## 隔离测试

`test/readonly.sh` 创建两套临时磁盘。独立的 `test/blocksource.py` 以非特权身份运行 CLI。每套从整盘指定范围、分区节点指定范围、整盘分区表三处各恢复一次同一份 48 字节 gzip，按原件逐字节核对。

| 逻辑扇区 | 恢复 | 续跑不重写 | 源被独占时离线验收 | 额外拒绝检查 |
|---|---|---|---|---|
| 512 B | 3 | 3 | 3 | 33 个参数、授权、占用及范围异常，2 个无读权限，2 个可写 |
| 4096 B | 3 | 3 | 3 | 同上 |

合计 6 份交付、6 次续跑、6 次离线验收与 74 次拒绝。无读权限的节点仍能完成计划，执行会在创建任务目录前停止。源镜像摘要均保持一致。

这是 Linux amd64 临时 loop 设备验证。权限不足、磁盘序号变化、内核依赖不可见等情况均应保留失败信息。尚未完成独立物理盘、热插拔、其他操作系统设备和商业工具盲评。受控测试不代表可以直接用于生产事故。
