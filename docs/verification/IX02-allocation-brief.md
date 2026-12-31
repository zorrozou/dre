# IX02h　离线查看当前分配统计

一个卷已经移交。需要回答“上一次检查发现多少空闲，哪个范围值得进一步核查”。可以只读受信的工作目录，查询上次已完成的[当前分配检查](../ALLOCATION.md)。不会重开源、输出目录或设备，不产生交付，也不指示可以覆盖哪段空间。

```sh
"$DRE" query --work "$WORK" --job "$PLAN_ID" --allocation-brief
# 仅限计划中已有 --allocation-bins 的记录。第二次请求使用上次返回的 snapshot
"$DRE" query --work "$WORK" --job "$PLAN_ID" --allocation-brief --limit 3 --snapshot "$SNAPSHOT"
```

Go 调用见 [QueryAllocationBrief](../../pkg/dre/allocation_brief.go)。`AllocationBriefQuery{}` 只返回合计，`Snapshot` 与 `Limit` 可选。应用层应保留作业、快照、选区和结果状态，不要只取 `free_bytes` 当作成功信号。

## 如何解释

- 时间点是保存检查结果时。即使输入文件还在，`checked_now` 也为假。更新检查结果需要经授权的运行或恢复操作。快照改变后，携带旧值的请求会失败。
- 位置相对被查的逻辑成员或所选分区。返回其范围、驱动、方法、任务状态与分配查询状态。四项总量分别是空闲、占用、未知、冲突。另有连续空闲段数和最长空闲段。无已确认空闲时没有最长段。
- `bin_count` 为 0 表示从明细重新统计。已有区间摘要时，可请求 1 至 16 个区间。先按空闲字节降序，再按起点升序，跳过无空闲区间。区间内部可以有占用、冲突和未知。若一个长空闲段横跨多个区间，不能用单个区间的空闲总量替代其长度。
- `partial`、`unsupported` 和 `not_matched` 保留。原盘是否变更、删除数据是否还在、文件是否完整，都无法靠本次离线读取判断。历史查询、旧文件投影、普通恢复作业及未完成状态不能使用此接口。

## 核对方法

1. 通过已有的受限作业读取接口取得单一快照，核对计划标识、算法选项、驱动版本、请求范围、状态、预算和禁止交付条件。按原有分区与成员校验记录复算分配报告摘要。原来未核实成员哈希时不会在离线查询中补出一条。
2. [明细](../../pkg/usage/saved_profile.go)从当前观察重建区间索引，逐段比对原结果与引用关系，再用和在线查询相同的规则汇总。无确定依据的空闲不加入已确认空闲。
3. [区间摘要](IX02-allocation-profile.md)没有保存逐条观察，只能核对已存摘要、区间几何、计数、最长段与边界的必要条件。校验和用于发现不一致。若整个工作目录都不可信，离线查询不能证明记录的出处或替代现场复验。

## 独立验证

- 在专用 Linux 实验机读取上一版生成的两类作业。移走输入和输出目录，检查工作目录文件未变。重写外层校验后仍拒绝 41 项相互矛盾的数据。另拒绝 30 组选项组合与 3 个过期快照。
- 五种文件系统 36 份查询，16 份保留部分状态。分条 GPT 样本、两处中断、成员 SHA-256 和独立的 XFS 实时数据成员另测。包含未设置读上限和显式累计预算。
- Go 公开接口单测核对未匹配的 3,017 字节、取消与快照选项。对接近有符号 64 位上限的位址做 22 项反例，另做 10 万次随机输入，明细与摘要在相同观察上交叉核对。

同一快照下，先移走测试镜像，再对 `query` 的完整标准输出离线分词。以下每行使用单独的实验作业。分词库和输入生成与 [IX02g](IX02-allocation-profile.md) 相同。

|保存的结果|完整查询 token|简要查询 token|再加最多 3 个区间的总 token|
|---|---:|---:|---:|
|前 8 MiB 明细|817,949|170|不提供|
|387 MiB 卷，1 个区间|632|180|232|
|同卷，17 个区间|1,823|175|315|
|同卷，256 个区间|19,336|175|315|

简要结果仍携带可追溯的作业和快照标识。四次测量仅反映这组样本的响应长度。没有对远端模型发请求，也没有测量计费、推理时间或恢复率。调用方已自行汇总时，应按实际传入的内容另计。

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestSavedAllocation$' ./pkg/usage ./pkg/dre
go test ./pkg/usage -run '^$' -fuzz '^FuzzSavedAllocation$' -fuzztime=100000x -parallel 2
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 DRE_XFS_V4=1 DRE_RESTART_TEST="$RESTART" \
  python3 test/allocation_brief.py "$DRE" "$PREVIOUS"
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 DRE_XFS_V4=1 TIKTOKEN_CACHE_DIR="$CACHE" \
  python3 test/allocation_brief_tokens.py "$DRE"
```

`PREVIOUS` 为可选的上一版 IX02g 程序，省略时由当前程序创建测试记录。最后一项只使用预置分词缓存。造样与挂载须在隔离实验机内进行。
