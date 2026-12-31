# RU03m　多次交付到底找回多少份不同的内容

同一内容可能有多个名字，也可能先从文件系统恢复，再从原始块雕刻出来。增量 PDF 的早期版本与后期版本还可能共用起点。先算回执，再按整件长度和 SHA-256 分组，保留每次交付的独立结论。清点过程不删文件，不合并实体，也不据此判断先后或恢复率。

按项目目录逐层查找交付件可用 [`dre folders`](RU04-folders.md)。这两项查询接受同样的作业，页令牌各自独立。

## 怎样查

```sh
dre inventory --work WORK --job ID1 --job ID2 --summary
dre inventory --work WORK --job ID1@SEAL1 --job ID2@SEAL2 --limit 16
dre inventory --work WORK --job ID1 --job ID2 --offset NEXT --limit 16 --token TOKEN
dre inventory --work WORK --job ID1 --job ID2 --duplicates-only --limit 16
dre query --work WORK --job ID1 --receipt-sha256 SHA256 --snapshot SEAL1
```

只接受同一可信工作区中已结束、无发布动作的交付任务，包括完成但存在缺口的 `partial`。列举、预估、诊断、未结束、重复作业编号、计划或检查点不匹配均整批报错。按参数顺序处理，每次读一份检查点。镜像和输出目录均可离线。各检查点独立读取，不能据此声称批次是同时采集的快照。

库入口是 `dre.QueryInventory(ctx, work, dre.InventoryQuery{Jobs: refs})`。每个 `dre.VersionRef` 可选填历史检查点摘要。查询返回所有作业实际采用的 `snapshot`。跨页保留作业顺序及筛选条件，正偏移必须传首个结果的 `token`。变更作业、次序、快照或重复筛选均使旧令牌失效。令牌只绑定一次查询的范围，不提供授权和来源认证。

- 每组按首次遇到的回执排序。默认 64 组，最多 256 组。偏移从零开始，页尾没有 `next` 时停止。`--duplicates-only` 按份数大于一筛选组行，保留全局统计。摘要不与页参数混用。
- `first_source` 是 `sources` 下标，`first_receipt` 是该作业普通回执的下标。均从零起算，只提供定位。用[按摘要查回执](RU03-receipt.md)逐作业核对，区分整件和碰巧具有同一摘要的片段。名字与历史版本另查[多任务名称查询](RU03-find.md)。
- `checked_now` 恒为假。需知道输出当前是否仍完整时，按各自原计划执行[独立复读](RU03-verify.md)。不在恢复现场就地打开文档或执行文件。

## 计算口径

| 字段 | 如何计数 |
| --- | --- |
| `totals.receipts`、`totals.bytes` | 已回读的普通输出份数与逻辑长度和。原始块附件与裁零副本另列 `excluded_raw_files`、`excluded_trim_files` |
| `whole`、`fragments`、`limited`、`hypotheses` | 四项之和为普通回执数。写入额度截断的副本单列。`prefix_fragments` 是片段中的前缀限制子集。推测补零即使碰巧匹配参考摘要也不进入整件 |
| `mapped`、`structured`、`verified` | 三项之和为整件数。依次表示文件系统映射、结构检查、格式驱动的内容校验，各自的实际覆盖范围以驱动为准 |
| `original_matches`、`original_contents` | 整件与任务提供的原件摘要一致的份数、至少有一份符合该条件的内容组数。原件依据需独立可信。相同摘要不替其他份数增加原件核对次数 |
| `contents`、`content_bytes` | 以逻辑长度与 SHA-256 组成的不同键数、每组只计一次的长度和。空文件可成组。片段、推测件和限额副本均不成组 |
| `duplicate_groups`、`extra_copies`、`extra_bytes` | 多份的组数、整件数减组数、整件逻辑字节减分组逻辑字节。实际占用受硬链接、稀疏区、压缩和共享等影响 |
| `confirmed_labels`、`distinct_labels`、`conflicting_labels` | 整件内按已证实路径与命名流二元组去重再求和、跨任务不同二元组数、对应多种内容的二元组数。按原拼写比较，不折叠大小写。跨卷同名也可能计入冲突 |
| `without_confirmed_label` | 无确认名称的整件份数，包含直接雕刻。隐藏别名、推测名称、目录授权范围外的别名均不参与统计 |
| `ntfs_shared_mapping_whole` | 已观察到其他删除对象共用映射的整件份数。保留 `ntfs_overlap_incomplete` 标志。缺少冲突记录不能证明独占 |

每次至多 128 个任务、524,288 个内容组和 524,288 个不同名称。名称和命名流的累计不同键字节上限为 32 MiB。超过容量、合计溢出、取消或任一输入错误不返回部分结果。分页会重新读检查点，不能把各批独立清点的不同内容数直接相加。需要合并更多任务或频繁查询时，可以另外建立[离线索引](RU03-catalog.md)。

## 复现与已知答案

在专用 Linux 实验机先编译 `./cmd/dre` 和 `go test -c ./pkg/dre`，分别命名为 `dre` 与 `restart`。基础测试只使用合成字节。`--images` 还用到 ext4 与 SquashFS 工具。

```sh
DRE_REMOTE_LAB=1 DRE_RESTART_TEST=./restart python3 test/inventory.py ./dre --images
DRE_INVENTORY_SCALE=1 go test ./pkg/dre -run '^TestInventoryCapacity$' -count=1 -v
go test ./pkg/dre -run '^$' -fuzz '^FuzzInventoryGroups$' -fuzztime=100000x -parallel 2
```

1. 17 个交付任务含 ext4 同名改写、目录外硬链接、SquashFS 空文件、重复 GZIP、Lucene 缺口和 PDF 增量版本。实际读回普通文件 25 份。整件 18 份，片段 5 份，写入额度截断 1 份，推测件 1 份。另有 4 件原始块附件和 1 件裁零副本。
2. 整件中 10 份是映射、2 份是结构检查、6 份有格式校验。归并为 6 种内容，额外 12 份。两份另有原件摘要支持。PDF 两个版本各一组。GZIP 同一内容有两份映射和六份格式校验，只有一份有预给原件摘要。14 个已授权名称归为 8 个不同名称，其中 1 个对应两种内容。
3. 移走全部源与输出后核实 1、2、4 组翻页、超大偏移和重复筛选。另将当前一个输出换为等长错误内容，历史清点不变，独立复读报告差异。24 种参数或范围错误拒绝。12 处修改后重算检查点摘要的矛盾分别在摘要和单行查询中拒绝。
4. 扫描、验证、发布、首件回执和完成后退出，续跑后各有 70 份相同整件、1 组内容。旧分页令牌失效。另用 100,000 次模糊测试核对分组、顺序及分页。
5. 只测内存分组时，1,048,576 次整件输入产生 524,288 组、524,288 个不同名称、137,438,691,328 个不同逻辑字节。下一组及下一名称均拒绝。三次实验约 1.1 秒，峰值常驻内存约 324–369 MiB。不含磁盘扫描、真实交付、检查点读取和解码时间，不能外推全流程速度。
