# 浏览一次恢复作业的目录

要回答“这次恢复了几个文件，为什么有这么多名字”，可以先查目录，再取单个候选的证据。一个 XFS 稀疏文件在样本中有 172 个名字，分布在根目录和两个子目录中。它只有一个文件对象和一份交付回执。

```sh
dre query --work "$WORK" --job "$JOB" --tree
dre query --work "$WORK" --job "$JOB" --tree --directory wide --limit 20
dre query --work "$WORK" --job "$JOB" --tree --directory wide --limit 20 --offset 20
dre query --work "$WORK" --job "$JOB" --tree --unplaced
dre query --work "$WORK" --job "$JOB" --tree --driver xfs --object "$INODE"
dre explain --work "$WORK" --job "$JOB" --candidate "$CANDIDATE"
```

[清单作业](SELECTION.md) 也可按目录查询。`list_only` 表示未逐件复核正文，`ambiguous_objects` 指出跨代次或树号冲突。查询只打开作业状态，移走源盘和输出盘仍可读。只反映上次提交的记录。需要复核交付实物时，使用原计划的 `resume`。工作目录包含其他线索，应由有权读取本次作业的人或进程持有。查询筛选不赋予任何读取源盘或交付正文的权限。

## 结果如何解释

1. 不给 `--directory` 表示根。目录名为区分大小写的完整相对名，不能用 `..` 或绝对路径。只看直接下一层。目录是从可证实路径聚合出的视图。空目录、仅有未知子项的目录、独立目录 inode 和符号链接不会凭空出现。
2. `entries` 按种类、名字、候选 ID 排序。`directory` 有子树里的路径和不同候选数量，`file` 有名字和可见性。`target_index` 从零开始，查本页 `targets`。同一对象的硬链接复用一条记录。路径相同但快照、代次、流或卷不同的对象分别保留。`--object` 过滤文件系统对象号，可能同时返回多个流或版本。
3. `counts` 统计满足本次查询条件的整个子树或线索集合。`paths` 是候选与确定路径的组合数。`candidates` 每个候选计一次。`deliveries` 和 `written` 按已保存回执计数。目录有交叉硬链接时，不能把子目录的计数直接相加。`rows` 为当前层行数，默认每页 64 行，上限 256。返回 `next` 时用作下一次的 `--offset`。
4. `--unplaced` 和 `--directory` 分开使用。`hint` 有旧名、缺失的父引用、不可见项或[替代标签](NAMES.md)。`unnamed` 没有名字。`carved` 是雕刻候选。一个拥有有效硬链接的对象也可能有未经证实的旧名，不能将两种视图的对象计数相加。查看 `hint` 的原始证据可以判断不确定原因。
5. `targets` 给出身份、状态、映射等级、字节数和回执数。`single` 仅在恰有一份已核实回执时出现，它也可能是分片。`fragment` 指定原长未知时的原始窗口。分片细节按 `candidate_id` 对照完整 `query` 的 `receipts`。`via` 指向同一范围合并交付的另一候选，绝不借此给雕刻候选补路径。
6. [Go API](../pkg/dre/tree.go) 支持 `dre.QueryTree(ctx, work, job, q)` 和 `dre.Browse(ctx, report, q)`。作业仍在执行时，跨次查询可能读取不同进度。需要分页一致性时，在内存中保留一次 `dre.Query` 的结果，然后重复调用 `Browse`。此版查询按需整理整个已保存报告，仍受 [断点预算](verification/PF01-capacity.md)（默认 16 MiB）约束，尚无大规模常驻索引。

在 `query --tree --unplaced` 的 `hint` 中，`name_change` 可解释[旧名称为何失效](verification/XF07-aliases.md)。`observed` 与 `changed` 按十进制字符串保存，比较时按无符号整数解释。仅在同卷同一 `timeline` 内有序，不对应墙上时钟。原来的 `d/target` 和当前同名文件可有不同候选编号。目录查询只指向已证明的当前文件。

## 原件、映射和交付要分开读

例如同一 NTFS 文件有正文和一个命名流。两条流各有自己的 `candidate_id`。只有正文匹配提供的整件摘要时，命名流不能共享这项结论。目录页显示 `targets[].original_sha256_result`，Go 调用方使用 `TreeTarget.OriginalSHA256Result`。

| 值 | 可以得出的结论 |
| --- | --- |
| `not_checked` | 当前保存的结果没有完成原件摘要核对的记录，包括仅列清单或没有指定参考摘要的任务 |
| `matched` | 完整候选与至少一个指定的 SHA-256 一致。还需独立核实名字、路径、版本和参考摘要的来源 |
| `different` | 比较已完成，与指定的所有摘要均不一致。这可能是不同对象或不同版本，不能单凭这个状态判定损坏 |
| `unavailable` | 当前无法确认整件比较结果，例如只有片段、目录范围不符或保存的证据不完整 |
| `hypothesis_matched` | 按假设填零后的内容匹配。仍按 `grade=hypothesis` 查看，`inferred_zero_bytes` 不属于实际读到的字节 |

`grade=mapped` 表示逻辑范围已覆盖。雕刻候选的 `grade=verified` 针对格式校验。`single.verified` 仅针对该次交付实物的复读。它们都不能代替前表的原件核对结果。即使摘要已匹配，也要另查 `receipts` 判断交付进度。目录页只展示原有报告中的证据，不重新读盘、不改变交付权限。旧客户端读取新增字段时应忽略未知值。旧页面没有该字段时，按没有可用结论处理。

[NTFS 受控样本](verification/M3-ntboot.md)在移走输入与输出后再次查询。用三个流验证未指定摘要、命中目标、无匹配及有缺段的情形。逐页查单条记录，与整页逐项核对。[带推测零的片段](HYPOTHESES.md)另测命中后保留假设等级。对原件摘要、路径或交付范围有疑问时，按候选 ID 查看 `dre explain`。

## 给 AI 返回多少内容

问题固定为列出指定目录的直接条目、路径数，及相应文件和交付情况。对同一次作业分别取完整 `query` 与覆盖该层的 `query --tree`。用已知名字、对象键、内容摘要、硬链接组和回执核实回答需要的信息一致。每轮重新造样。下表为三轮最小值与最大值，节省量按同一轮配对计算。

| 查询任务 | 完整报告 token | 目录查询 token | 单次少输入 token | 降幅 |
| --- | ---: | ---: | ---: | ---: |
| NTFS 根目录，备用引导，3 条流，1 条与参考摘要匹配 | 2498–2553 | 569–598 | 1910–1955 | 76.3%–77.2% |
| XFS 根目录，两个子目录和一个直属名字 | 14232–14242 | 391–402 | 13837–13843 | 97.2%–97.3% |
| 同一镜像，列出 medium 的 20 个名字 | 14232–14242 | 1183–1194 | 13045–13051 | 91.6%–91.7% |
| 同一镜像，列出 wide 的 151 个名字 | 14232–14242 | 6685–6696 | 7543–7549 | 53.0% |
| Btrfs 根目录，两个目录入口 | 4932–4973 | 117–126 | 4806–4856 | 97.4%–97.6% |

表中为加入原件比较字段后三轮重新造样的结果。此前的数据见[原目录页测量](https://github.com/zorrozou/dre/blob/a166ffe3ea27d7cb0aa72fc11395aacb0ccae6f7/docs/TREE.md)。

**测量边界。** 两边都使用排序后的紧凑 UTF-8 JSON，按 [tiktoken 0.12.0](https://github.com/openai/tiktoken) 的 `o200k_base` 计算静态返回值。计数不含提示词、工具说明、请求、模型推理、生成或其他调用。没有扣费数据，也没有假定现场程序无法先筛选。已有脚本能直接给出所需字段时，节省量可能很小。目录查询也不减少已完成的盘面扫描。索要全部证据时仍然使用完整报告。

## 复测

[测试脚本](../test/tree.py) 在指定 Linux 远端以私有挂载空间和独立普通文件造样。每个场景执行后移开镜像和交付目录，确认状态文件没有改变。可设置 `DRE_NTFS_PREVIOUS` 指向 `9a45fdf` 构建的版本 5 程序，离线读取它的普通、摘要筛选和仅清单三份作业。两版读取同一最终断点，保留累计读量和原有报告。另测 4 个 XFS 删除对象的 5 份回执、3 个历史别名、XFS 与 Lucene 的 1 份联合交付、Btrfs 两个树号和 ext4 原始字节与同名目录冲突。路径缺失和不合法参数有拒绝用例。

```sh
export DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1
python3 test/tree.py ./dre
# 仅做可选计数，环境预先提供 tiktoken 0.12.0 与官方 o200k_base 表
DRE_COUNT_TREE=1 python3 test/tree.py ./dre
```

默认只统计序列化字节，编译和运行 DRE 不依赖 Python 或分词包。计数工具只在隔离测试目录使用。上述 CLI 来自 [9dc5f9d](https://github.com/zorrozou/dre/commit/9dc5f9d)，Linux amd64 SHA-256 为 `2fd71c7fa1c2d7ea91e4ef58f3e9106a386747bbf663bd442646584abfe481b2`。
