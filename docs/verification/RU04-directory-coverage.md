# RU04m　哪些名字能追到根，先查哪些缺口

先查完整父链、缺名、断开各涉及多少个名字。若一条记录经过多个缺名目录，只在离它最近的一组缺名里统计一次。断开的记录优先归入断开原因。完整的单条父链仍可单独查看。

```sh
dre query --work "$WORK" --job "$ID" --directory-coverage --limit 5
dre query --work "$WORK" --job "$ID" --directory-entry "$REF" --snapshot "$SNAP"
dre query --work "$WORK" --job "$ID" --directory-coverage --snapshot "$SNAP" \
  --hint-kind file --hint-state deleted --limit 10
```

第一条读取[已完成的目录诊断](RU04-directory-snapshot.md)，返回 `snapshot` 以及最多 5 组缺口。从一个缺口取 `example_ref`，将其与同一回复中的摘要代入第二条，查看[断开的具体证据](RU04-directory-entry.md)。第三条例子只清点状态为 deleted 且条目类型为 file 的行，有些旧目录项类型未知，需要另查。可使用[目录树筛选条件](RU03-directory-hints.md)。不传 `--limit` 时只返回计数，传入时范围是 1 到 32。

超过一页时，可按[缺口组的偏移继续翻页](RU04-directory-gap-pages.md)。要查看某组包含哪些名称，请[按同一缺口逐项核对](RU04-directory-gaps.md)。

## 数字分别表示什么

- `status` 是作业状态，`report_status` 是目录检查本身的状态。先看 `probe_matched`、`probe_unsupported`。未识别或不支持的卷可能返回零行。以 `report_` 开头的计数覆盖整份报告，反映省略名称、未关联的叶页、不可读块和已记录的问题条数，不随查询条件变化。
- `matched_rows` 为符合筛选的树行数。减去没有名称观察的 `rows_without_observation` 得到 `observed_names`。根、占位目录和冲突页本身都可能没有名称记录。不同原始名称即使显示成同一个字符串，也分别计数。
- 同一个父编号、目标编号、原始名字节、类型和目标状态组成一个名称身份。重复证据只增加 `observations`。筛选证据类型选中一行后，统计该行所有观察，代表编号选择符合筛选的那次观察。
- `groups` 按条目的目标状态和类型分别列出名称数与证据数。每组的 `rooted`、`gapped`、`detached` 相加等于 `names`。保留现存、删除、未核实编号的区别。目录树中的 active、released 说明目录页状态，可能与该名称观察所指记录的状态不同。
- `gap_groups` 为全部缺口组数。`gaps` 以目标状态、原因和所在对象编号分组，先按受影响的不同名称数降序，再按上述三项的文本顺序排列。只展示前几组时，不能用这些组之和代替全部缺名与断开数量。
- `missing-name` 指父链可接到根但中间有占位符。其余原因按单条复核中的停止位置归类。缺父编号时记录该目录本身。循环按每条路径遇到的第一个重复对象分组。深度和长度限制只能说明显示边界，不能断定上级缺失。

所有统计都针对本次已观察的名称。一个文件可能有多条别名，单条旧名也可能无法对应任何内容。没有完整的删除前清单时，不可据此计算原文件、原始目录或可用数据的恢复率。

清点时仍检查全树。完整显示路径累计达到 32 MiB 后，不允许靠筛选跳过超限记录。详见[深目录对照](IO01-directory-walk.md)。

## 在专用实验机上逐页独立重算

| 目录作业 | 树行 | 不同名称 | 观察次数 | 无名称观察的行 | 缺口组 |
| --- | ---: | ---: | ---: | ---: | ---: |
| ext4 小目录，默认 | 12 | 7 | 7 | 5 | 2 |
| 同一目录，另取现存目录名 | 12 | 9 | 9 | 3 | 2 |
| 同一目录，含普通现存文件 | 14 | 11 | 11 | 3 | 3 |
| ext4 历史，默认 | 9 | 6 | 6 | 3 | 1 |
| 同一历史，另取现存目录名 | 9 | 8 | 8 | 1 | 0 |
| 同一历史，含普通现存文件 | 714 | 713 | 756 | 1 | 0 |

另测 XFS V4 稀疏目录。选择 `v4-released-names` 时有 123 条删除记录和 217 条 [untracked 弱线索](XF07-v4-untracked.md)。未采集现存名称时 340 个名称分到 4 组缺口。允许[增加现存目录名](RU04-directory-parents.md)后共 343 个名称，均能将路径连到根，217 条弱线索的证据等级维持原判。

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^(TestDirectoryCoverage|FuzzDirectoryCoverage)' ./pkg/dre
python3 -u test/directory_coverage.py "$LAB/dre"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzDirectoryCoverage$' -fuzztime=100000x -parallel=3 ./pkg/dre
```

Go 入口为 `dre.QueryDirectoryCoverage(ctx, work, id, pin, query)` 或同名 Engine 方法。首查可传空的 pin。测试包括两份未识别的输入、16 组错误用法、分区条带续跑和 10 万次独立父链核算。可在 Python 命令尾部附上一版程序路径核对旧的分页响应。
