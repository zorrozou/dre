# ET07c.2　单独交付带有零假设的副本

已知稀疏空洞按文件系统语义读取为零。两个相互独立的叶页之间没有父索引，无法从间隔本身推断原来是空洞、另一张数据页还是别的文件。默认的 [raw-leaves](CHAINS.md) 拒绝跨过这些位置。只在调用方要求探索“这段恰好全为零”时才尝试生成条件副本。恢复依据、命名和预算都单列。通用的 `--allow-partial` 不授予这种权限。

## 使用和解读

在只读镜像内选择已经确认起点和块长的历史卷。以下示例假定整个镜像就是原卷。按实际情况添加 `--read`，先检查范围、工作位置、策略及预算，再按批准的计划编号执行。

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver ext4 --method raw-leaves --prior-block-size 4096 \
  --orphan-gap-policy zero-hypothesis \
  --max-inferred-gap-count 256 --max-inferred-gap-bytes 67108864 > "$PLAN"
dre run --plan "$PLAN" --approve "$PLAN_ID"
dre query --work "$WORK" --job "$PLAN_ID" --tree --unplaced
dre explain --work "$WORK" --job "$PLAN_ID" --candidate "$CANDIDATE"
```

- `zero-hypothesis` 只解释没有父索引的区间间隔。读错误、主动屏蔽的字节、缺失成员、FAT 的物理邻接猜测均不能因此被填零。没用到假设的完整结果保留原有等级。
- 文件名加 `.hypothesis.bin`，候选 `grade` 为 `hypothesis`，任务状态为 `partial`。`readable` 排除假设，`inferred_zero_bytes` 记录假设长度。内容清单以 `inferred_zero` 标出每个逻辑起点和长度，与 `known_zero` 区分。目录查询对无名文件也保留这个字段。
- Lucene 的头、尾标和校验值都必须有依据。结果 `conditional` 表示按该假设组成的字节通过 CRC32。`hypothesis_sha256` 是这份副本的摘要，写出时与重新生成的字节核对。交付凭据中 `verified` 表示重新读取交付文件核对一致，不能用来确认未知区原来确实是零。副本本身、凭据和作业汇总都单列推测字节数。
- `--match-sha256` 可以限制只交付匹配的副本。匹配不会改变恢复等级和来源依据，摘要不匹配或目录授权不符就不交付。普通 `--check-stream` 跳过推测副本。作业比较的字节量包含实际写出的副本，`hypotheses`、`inferred_zero_bytes` 另列。这样的副本不计入 `whole` 和 `newly_whole`。
- 索引和断点绑定同一方法、旧块长、策略和搜索上限。更换策略或收紧搜索范围须新建计划。已有授权只能用于原计划。

## 控制搜索成本

| 参数 | 默认值 | 计量内容 |
| --- | ---: | --- |
| `--orphan-gap-policy` | `reject` | 仅 `zero-hypothesis` 才允许探索 |
| `--max-chain-depth` | 64 | 每条路径的页数 |
| `--max-chain-states` | 65536 | 整次区间组合的状态数 |
| `--max-chain-edge-checks` | 67108864 | 同一轮的工作单位，包括索引、复制、筛选、重叠和物理范围排序。不同实现间不能直接比较数值 |
| `--max-inferred-gap-count` | 较小的状态上限或 1048576 | 所有分支新尝试的假设间隔数 |
| `--max-inferred-gap-bytes` | 4294967296 | 所有分支新尝试的假设字节数 |

两项间隔预算只适用于零假设模式。命令行显式上限必须大于零。不同组合中反复考虑同一间隔可能反复计费。计量不等于最终副本使用的推测字节。现有读量、写量、记录上限、候选数、树页及临时内存限制同时生效。单独调高某项不能解除其他限制。大量相容叶可能产生许多分支，超限报告 `budget_exhausted`。

## 给开发者

[独立模块](../examples/hypotheses/hypotheses_test.go)演示怎样用自定义记录、已知两端和中间间隔接入同一套交付规则。选择方法后实现 [fsdriver.PriorChains](../pkg/fsdriver/prior.go) 和 `WithPriorLayout`，只有支持该策略的方法才能接收 `dre.PriorChainOptions`。选择后必须先验证记录、两端数据和格式依据，在匿名历史对象中以 `fsdriver.AssumedZero` 和原因描述间隔，不赋予物理地址。对象起点和结尾必须有依据。

常规 `View.Read` 对 `AssumedZero` 返回状态和区间，不提供虚构字节。`Exact` 在穿越该区时无法给出完整值，`Trace` 将其记为推测。只有引擎内部校验与写出环节可临时渲染这种区间。交付时核对源区间、候选清单、计划、摘要和写出记录。若驱动使用 `WalkChains`，必须把 `ChainAssumedZero` 和 `ChainHole` 分开传递。已观察到的数据读失败时不能转成前一种状态。

## 指定远端记录

[完整试验](../test/rawgaps.py)随 `DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 运行，隔离内核造样另加 `DRE_PRIVATE_MOUNT=1`。在有获准旧程序的环境可以把它作为脚本第二个参数。旧程序用于内容对照，交付标签及成本按 DRE 自身语义验收。

- 7 种块长分别验证默认拒绝、残片授权、显式拒绝、零假设、故意读取缺口、错误摘要与目录限定。4 KiB 样本有 20489 字节，16393 字节有依据，4096 字节是假设。另造一个校验值末字节恰好为零的例子，缺少这个字节时拒绝输出。
- Linux 内核生成 64 MiB ext4 镜像。只保留 5 张叶及 1536 处数据，移除 inode、父索引、日志及其他元数据。1535 个空洞中 1531 个有叶内依据，4 个跨页间隔共 16384 字节。默认无交付，显式假设后输出 12578715 字节，与原件和旧程序逐字节相同。该次 DRE 作业计量读取 241892930 字节，包含多条尝试路径。不能据此估算现场吞吐或恢复率。
- 文件系统批次、写出、发布、登记凭据和索引就绪 5 处中断后各恢复两次。深度、状态、工作、假设字节及输出字节 5 类超限无错误交付。8 类检查点单项不一致在重算外层摘要后仍被拒绝，原输出不变，恢复正确检查点后可继续。此验证针对记录不一致，作业目录本身仍须可信。
- [读取检查](../internal/content/hypothesis_test.go)跨 64 KiB 分块边界复测，保留已知空洞和真实缺口。独立消费方验证 API 的可见结果和调用者修改原参数后的隔离。
