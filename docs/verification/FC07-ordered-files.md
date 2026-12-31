# FC07a.6　有序分配图与完整文件认领

## 一次恢复要回答的两个问题

1. 哪些字节值得查找文件头？只在显式要求 `--scan-confirmed-free` 时，利用当前分配图限制起点。
2. 找到一个文件后，哪些证据允许单独导出？先重新检查整个区间，再复核该卷上所有可列举的文件映射。已经被文件认领的区间、尾块、保留区、缺失或未确认区域均不得当作独立空闲副本交付。文件系统恢复仍走原有验证与导出流程。

## 新驱动的接口

[有序分配图](../../pkg/usage/carve_partition.go)要求驱动在裁剪后的每个查询中按偏移递增，连续给出非空、不重叠的区间。证据不确定时显式返回 `Unknown`。实现 `OrderedCarveAllocation() bool` 且返回真，表示这一调用满足上述条件。显式承诺仅在当前配置有效。不要仅凭支持普通分配查询就开启。

| 驱动角色 | 可选方法 | 如何复核认领 |
| --- | --- | --- |
| 仅提供排除证据的 `PartitionGuard` | 指定一个有序防护方法 | 完整 `CarveClaims` |
| 输出文件的 `OrderedAllocation` | 默认扫描器，不指定方法 | 另开完整的 `Open`，应用所有已知映射，独立于交付过滤 |

`ForFreeScan` 在制定计划和执行时检查角色。保留原来的 `CollectFreeRanges` 与 `CheckCarvePartition` 接口。新入口 `CollectOrderedFreeRanges` 和 `CheckOrderedCarves` 共用同一套完整性校验。文件候选使用文件内偏移，只有卷上的原始雕刻区间参与分配复核。见[扫描](../../internal/engine/free_scan.go)、[分配复核](../../internal/engine/carve_partition.go)与[认领](../../internal/engine/free_carves.go)。

需要同时指定 `--free-carves-only`，保留[原模式](FC07-free-scan.md)的预算和互斥约束。默认文件扫描的计划额外记录 `+mapped-scan/1`。续跑时重新检查驱动、分配证据与角色。原来的防护模式保持其算法标识。本次只增加接入契约，已有驱动支持范围以其单项验证为准。

## 可重复验收

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestOrderedFiles' ./pkg/usage ./internal/engine ./internal/job
```

- [接口](../../pkg/usage/ordered_files_test.go)核对 12 种角色与方法组合。相同分配图在两种入口得到相同的范围统计和阻挡区间。预算不足、读取失败、末项重叠、遗漏尾部、能力关闭和取消时不返回半份结果。
- [混合候选](../../internal/engine/ordered_files_test.go)用 100,008 段分配记录验证 6 个雕刻区间。2 个遇到已用块，2 个遇到文件认领，2 个通过。普通路径保持已有预算规则。
- [端到端模型](../../internal/engine/ordered_recovery_test.go)在 16 KiB 测试源中放入五份已知原文。占用区内的起点跳过，跨入占用区的候选被拦截，原件及同一文件尾块内的独立文件头按认领拦截。仅 14,336 字节处的 155 字节原文经独立雕刻交付。删除对象由文件系统路径另行交付。换成未选中的现存对象后，仍保留这两次认领。
- 两种对象分别在建档、写批次、验证、发布和完成处中断。10 次重开逐字节核验结果，撤回能力或分配图报错的 20 次尝试均拒绝。[检查点](../../internal/job/ordered_files_test.go)额外检查两种合法角色和 16 种不一致状态。
- 在隔离测试机另跑 `-race`、`go vet`、外部驱动编译、[六类卷](../../test/freecarves.py)及 [XFS V4](../../test/xfs_v4_free_scan.py)验证。模型结果不用于估算实盘恢复率。
