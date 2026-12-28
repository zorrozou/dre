# 给文件系统驱动做一致性检查

FS04c · [公开包](../pkg/fsdrivertest/check.go) · [可运行示例](../examples/conformance/conformance_test.go) · [接入指南](DRIVER_GUIDE.md) · [方法索引](FS_METHODS.md)

写完第一个可读驱动后，先在自己的模块里试 `fsdrivertest.Check`。它只需要可信驱动和你已经授权的只读卷，不接收路径，不创建作业或恢复目录。用小样本就可以复现首批正常、重新打开后遗漏依赖缓存的第二批这类问题。每个断点都新开扫描器，并用另一种批量大小完整再扫一次。

## 从已知原件出发

驱动接口检查后必须进入[正式恢复验收](FS_ACCEPTANCE.md)。该步骤使用实际构建的命令行和独立原件，覆盖所有登记驱动的六项要求。见[分项记录](verification/FS05.md)。

1. 用独立程序写入文件，记录原文摘要、预期卷、对象、代次、快照和流，不从待测驱动反推标准答案。准备未匹配、已识别但不支持、可枚举三组输入。为可读样本加缺口，检查仍然能说明什么。
2. 对每份样本调用 `fsdriver.ReaderView` 和 `fsdriver.NewVolume`。成员 ID 与角色按正式输入约定。多成员驱动声明 `ValidateMembers`，离线成员保留大小并将 `View` 设为 `nil`。
3. 传入驱动、卷和 `Options`。默认要求匹配。指定 `NotMatched` 或 `Unsupported` 时只检查探测结果，不进入 `Open`。需要校对内容时，把已知原件的 SHA-256 十六进制写入 `Digests`，键用完整的 `fsdriver.Key`，留空由引擎分配的 `StorageVersion`。
4. 先判断错误，再断言结果数、问题数、已验证文件数、字节数。原件表可以只列一部分文件，额外对象和可能的误报要另作断言。即使扫描没有任何结果也可能符合接口约定。

示例的两个快照分别存放 `first` 和 `next`，两个不可读的记录刚好占一整批，还剩一个空文件。期望 3 个对象，2 个问题，3 个断点，3 份原件合计 9 字节。详见[完整代码](../examples/conformance/conformance_test.go)。在单独 Go 模块中替换导入路径和造样过程即可使用。

如果还实现了 `Locator`，单独用 [CheckLocator](LOCATOR.md) 验证已知起点和长度。普通 `Check` 不从单卷样本臆测外层扇区填充、额外备份和偏移。

## 它检查什么

| 阶段 | 必须成立 | 如何定位失败 |
| --- | --- | --- |
| 注册、探测 | 驱动标识有效且稳定，两次相同输入探测一致 | 排查时间戳、随机顺序、可变的全局数据 |
| 取消 | 对匹配样本，预先取消时 `Probe`、`Open`、首次 `Next` 均返回可识别的 `context.Canceled` | 扫描缓存、空目录和无须 I/O 的分支也要检查上下文 |
| 成员 | 直接请求位于授权视图内，累计请求量未超限 | 即使驱动吞掉越界或超预算的读错误，最外层仍返回失败 |
| 批次 | 共享[正式检查](../internal/catalog/batch.go)验证步进、边界、对象身份、路径、证据、原始字符串和副本 | 避免无效的名字字节被 JSON 转成替代字符后误用。原始名字请走 [names](NAMES.md) |
| 断点 | 首轮每个起始游标重新 `Open`，相同批量的整个批次含问题列表保持一致 | 检查页边界、前批缓存、空批和最后一批 |
| 批量 | 第二轮的对象顺序和元数据保持一致，允许不同分批和问题分组 | 默认改成每次一个，首轮为一个时改成 128 |
| 数据 | 键唯一、映射可构造，指定的完整对象摘要逐个相同 | 缺口、推断、残片、未决对象和漏掉的预期键都不能冒充原件 |

默认每批 64 个对象，每轮最多 4096 批和 4096 个对象。全程逻辑请求上限 512 MiB，待验证正文合计 128 MiB，解码使用 `fsdriver.DefaultExpansion`。`Report.Batches`、`Objects`、`Issues` 只数首轮，`Reopens` 只数按游标重开，`ReadBytes` 包含重复探测、重放、变更批量和有摘要的正文读取。它在成员边界计量，无法推算物理盘读量或执行成本。

## 实测和界限

通过[独立造样](../test/driverfixtures.py)和[内置驱动入口](../pkg/dre/conformance_test.go)，在远端以每批 8 个再每批 1 个进行对照。加入 ROMFS 后 16 个已登记驱动第一遍 309 个对象，48 次按游标重开，全部逐批一致。对象包含有证据的各层条目，可能存在隐藏版本。这里的数字只说明扫描接口的表现，不能当作找回率。

| 样本 | 对象 | 按游标重开 |
| --- | ---: | ---: |
| Btrfs RAID1 与只读快照 | 18 | 3 |
| [CramFS 大端、移位根和空洞](verification/CR-cramfs.md) | 7 | 1 |
| [EROFS 多种映射](verification/ER-erofs.md) | 12 | 2 |
| ext4 | 4 | 3 |
| F2FS 带校验 | 36 | 5 |
| exFAT 4096 字节扇区 | 30 | 4 |
| FAT12 | 30 | 4 |
| [HFSX 双叉](verification/HF-hfsplus.md) | 90 | 12 |
| [ISO 9660 多段文件](verification/FS-iso9660.md) | 13 | 2 |
| [JFFS2 节点重放](verification/FS-jffs2.md) | 17 | 3 |
| NTFS | 4 | 1 |
| OverlayFS 叠加 ext4 | 13 | 2 |
| SquashFS 压缩卷 | 11 | 2 |
| [ROMFS 硬链接及多级目录](verification/RO-romfs.md) | 13 | 2 |
| [UDF 光盘视图](verification/UD-udf.md) | 5 | 1 |
| XFS | 6 | 1 |

[故障驱动](../pkg/fsdrivertest/check_test.go)覆盖 22 种异常行为，另验选项、预算、漏件、错误摘要和稀疏区。共享驱动并发 32 路，带竞态检测运行 20 遍。[路径随机输入](../internal/catalog/batch_test.go)执行 50 万次。以下命令只在已授权的隔离 Linux 实验环境运行。

```sh
DRE_REMOTE_LAB=1 scripts/verify-driver.sh
go test -race -count=20 ./pkg/fsdrivertest
go test ./internal/catalog -run '^$' -fuzz=FuzzPathCopy -fuzztime=500000x -parallel=8
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 python3 test/driverfixtures.py
```

该包使用进程内可信代码，不能隔离恶意插件、强制停止死循环、证明随机时刻取消、验证重新启动进程后的持久化或证明磁盘格式解析正确。只检查真正到达成员视图的读请求。未提供摘要时不遍读正文。仍需在正式引擎验证任务授权、原盘不变、目录范围、结果分级、断点和索引、外部原件及反例。可参考 [TinyFS 集成试验](../examples/tinyfs/tinyfs_test.go) 和 [成员身份验证](MEMBER_CHECKS.md)。
