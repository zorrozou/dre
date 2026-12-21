# 如何从离线对象清单组成文件

[FS08a](https://github.com/zorrozou/dre/issues/31) · [清单](../pkg/inventory/inventory.go) · [条带](../pkg/inventory/stripe.go) · [完整示例](../examples/inventory/inventory_test.go) · [Hadoop 对照](../examples/inventory/hdfs_test.go)

同一份文件的三个块来自三个存储节点。如果第二个块已经换代，新的同名块不能替代旧版本。恢复程序还必须区分“对象不存在于这次采集”“有删除标记”“知道对象但没有内容”“全部副本校验失败”和“对象存在且长度为零”。

## 使用顺序

1. 驱动提供已核实的采集时点和命名空间。由调用者确认池、卷、命名空间快照与成员版本一致。授权范围必须覆盖完整校验单元。不要使用外部路径打开清单中的名字。只将已在授权卷里的读取范围交给 `inventory.New`。冻结后的清单不会发现新对象或连接服务。
2. 用 `NewKey(pool,raw,version)` 形成不透明键。池和版本各不超过 1024 字节，不能为空。原始键允许 1 至 1024 字节，内部为小写十六进制。`a//b/../x`、`a/x`、`a/x/` 不会被清理成同一个对象。版本顺序、所选删除标记、协议中的空版本标识和时间关系由上游确定，不能靠字典排序。`Lookup` 精确查找，不自动查找其他版本。
3. 一个 `Entry` 是一个确定版本。`Present` 的非空项给出对象长度、校验单元大小和若干完整副本。每一份提供授权成员及其版本和字节偏移。分散物理块可由驱动预先组成只读成员视图。空对象没有副本。`Revoked` 和 `Unavailable` 分别为删除和不可用。缺项返回 `Absent`。同键重复、版本错配、同一成员上的重叠副本和边界错误被拒绝。不同成员若共享同一个来源，独立性必须由采集证据来确认。
4. 按元数据给出文件的 `[]Part`，将每段逻辑位置与精确对象版本、对象内起点对应。`Stripe.Parts` 可表达固定数量的对象按单元轮转、对象填满后切换到下一组的布局。它根据对象序号调用格式提供的键函数，避免用物理盘数猜测对象位置。其他布局直接提供区间。父快照只在格式明确允许时使用[继承判断](LINEAGE.md)，不要在缺项时自行回退。
5. `Manifest.Resolve(ctx,window,parts,verify)` 先检查完整窗口、位置、预算和边界，再逐份读取。核验函数收到对象键、成员内位置、该单元在对象中的位置和完整私有字节。必须用可信依据检查整个单元。即使只需其中 1 字节也不能仅校验该字节。单元的最后一段按真实对象长度截断。只有当所有通过校验的内容一致时才选择一个位置。调用错误或取消时整个批次失败。
6. 每条结果保留采集标识、对象键、对象内区间、完整校验区间、每一份的证据及最终的文件 `Run`。只有 `Present` 可作为数据来源。其余状态带原因留下缺口。可将按序排列的 `Run` 接入 `Volume.Map` 或对象提交入口，复核重读范围、版本、声明和交付授权。缩小到局部文件窗口时要保留原始位置。超出预算分批映射，并重新核对窗口接缝。

单张清单最多 262144 项、1048576 个位置，每项最多 64 份副本，单元最大 16 MiB。一次解析最多 65536 段、262144 份单元校验，累计按完整单元和全部候选计 64 MiB。无隐式缓存，两个片段重复引用同一单元也重新计费。全任务仍受引擎读取预算限制。

## 哪些证据需要另行提供

| 场景 | 已能复用 | 缺少这些证据时的边界 |
| --- | --- | --- |
| [HDFS](https://hadoop.apache.org/docs/current/hadoop-project-dist/hadoop-hdfs/HdfsDesign.html) | 按块池、块号和代次查找，按校验单元选择副本 | 没有匹配的 FsImage、EditLog 和块清单时，只能报告孤立块。CRC 不能证明文件名或块的先后顺序 |
| [CephFS](https://docs.ceph.com/en/latest/cephfs/file-layouts/)、[RBD](https://docs.ceph.com/en/latest/rbd/rbd-snapshot/) | 对象组轮转、片段裁剪、版本和副本 | 仍需池、布局、快照时点和对象命名证据。RBD 父子覆盖和 CephFS 命名空间分别验证 |
| [S3 对象键](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-keys.html)和[版本](https://docs.aws.amazon.com/AmazonS3/latest/userguide/versioning-workflows.html) | 保留原始键、版本和删除标记。等长同名也分开 | 只用授权导出，不推断原路径、缺失版本的内容或未启用版本控制时的历史 |

## 指定远端的复测

2026-12-21，Linux amd64，Go 1.26.8。测试不提供集群连接、NameNode 日志解析、对象服务客户端、纠删组重组或云端版本发现。以下均为公开接口的受控输入。

- 三路轮转、64 KiB 单元、每个对象 256 KiB。将 2717921 字节先独立轮转写入 12 个对象，倒置输入顺序，从第 8 个字节开始核对 42 段、166 个校验单元，共 2717914 字节。50 万次随机输入用逐字节轮流写入模型比对，16 轮竞态。另测大偏移、短尾、先验拒绝、回调取消、重复位置、空对象、异池、异代、同名路径和二进制键。
- [Apache Hadoop 3.5.0 对照生成器](../test/ref/HdfsUnits.java)用 BlockMetadataHeader 和 DataChecksum 创建并回读六份校验记录，组合 CRC32、CRC32C 和 512、1024、4096 字节单元。每次对照同一份 524361 字节原件，合计 3334 个单元。第一份副本在第二单元失去一个正确字节，第二份在 73 字节尾单元最后缺 1 字节，六组均完整恢复。再让两份同代副本的第二单元都损坏，六组都只留下该单元的缺口。即使手边有逐字节相同的旧代，也未使用。
- 校验记录由官方库生成，块号、代次、采集时点和副本关系由试验显式提供。没有运行集群或解析真实生产镜像。测试辅助程序使用 Java 21 和 Hadoop 的 client-api、client-runtime、日志依赖。主程序和 Go 包不需要 JVM。

在指定远端准备 Java 21 和匹配的 `DRE_HADOOP_CP` 类路径，启用独立对照。

```sh
export DRE_REMOTE_LAB=1 DRE_HADOOP=1
go test -race -count=16 ./examples/inventory
go test ./examples/inventory -run '^$' -fuzz='^FuzzObjectStripes$' -fuzztime=500000x -parallel=8
python3 test/hdfsunits.py
scripts/verify-driver.sh
```
