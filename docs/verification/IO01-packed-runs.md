# IO01f　按区间读取带缺口的位图

## 解决的问题

读取分配位图时，逐个簇做一次随机查询会重复计算位置、检查缓存和加锁。大段连续相同的位可以一次交给上层。零与一对应的分配含义仍由文件系统驱动解释。此项先提供共用方法，各驱动的支持范围按单项验证记录确定。

## 接入

[Table.WalkBits](../../pkg/cluster/bit_runs.go)用于位宽为 1 的 [Table](../../pkg/cluster/table.go)，支持 LSB0 和 MSB0。起点、长度和返回位置均以表起点为零，单位为位。调用方须先验证文件系统几何、元数据覆盖和最大工作量。

```go
err := table.WalkBits(ctx, first, count, runLimit, func(run cluster.BitRun) error {
    if !run.Known {
        return onUnknown(run.First, run.Count)
    }
    return onKnown(run.First, run.Count, run.Set)
})
```

- 只在请求范围内返回最长的同值、同已知性区间。按表内 4 KiB 页取数据，沿用底层视图的已知性判断。缺失或不可读的一个字节影响其覆盖的 8 个位，再裁剪至请求边界。
- 每次在锁内复制本页相关数据与已知性，锁外调用访问函数。允许在访问函数里重新查询同一张表或由其他线程使用。保留原有 `At` 和[已知完整位图接口](../../pkg/cluster/bitmap.go)。
- 预算按实际输出段计数，包含未知段。跨页同值区间只计一次。总读取仍受授权视图与调用方预算约束。取消、访问函数拒绝、视图返回错误或预算不足时立即停止。**失败后必须作废已经发出的前缀。** 底层能够定位为缺口的介质读错与视图级失败分别验收。

## 指定实验机上的验证

[测试](../../pkg/cluster/bit_runs_test.go)用独立逐位算法对照两种位序、裁剪、跨页、缺口、预算，固定 2,892 组，另运行 100,000 次随机输入。8 个并行遍历每次都在回调内读取另一页，各收到 513 段。两种接近有符号 64 位上限的寻址均正确。局部读错形成未知扇区，视图级报错使整次遍历无效，恢复读取后可重新得到完整结论。

大尺度用例按需生成 402,653,184 字节的位图，记录 98,304 次 4 KiB 读取，共 3,221,225,472 位，保留 3 个连续区间。以每簇 4 KiB 计算，它对应 **12 TiB 逻辑地址**。没有创建或扫描 12 TiB 的文件系统，未测实际磁盘速度。

同一 1 MiB 内存位图，8,388,608 个位置，逐位 `At` 与 `WalkBits` 均核对位数、置位数及区间总数。下表为三次各一次遍历的耗时中位数。

| 位图分布 | 一次输出段数 | 逐位查询 | 连续遍历 |
| --- | ---: | ---: | ---: |
| 每 4 KiB 反转 | 256 | 185.37 ms | 1.56 ms |
| 逐位交替 | 8,388,608 | 169.76 ms | 127.88 ms |

前一组节省较多，后一组仍需逐位回调。累计分配量约由 1,067,008 字节增加至 1,071,104 字节。这里测的是逻辑位图遍历，不能直接推算完整恢复时长、峰值内存或业务吞吐。

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestBitRuns' ./pkg/cluster
CGO_ENABLED=1 go test -race -count=1 -short ./pkg/cluster
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzBitRuns$' -fuzztime=100000x -parallel=3 ./pkg/cluster
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkBitRuns$' -benchtime=1x -benchmem -count=3 ./pkg/cluster
```
