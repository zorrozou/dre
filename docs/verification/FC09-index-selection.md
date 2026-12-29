# FC09k　从报告中指定需要取回的文件

同一镜像可能有多处相同内容，验明摘要也不能指定取哪一处。先保存索引和报告，再明确选中报告中的候选。例如，合成 ext4 卷上一轮可交付 3 件共 427,501 字节。只选未重叠的 PNG 后，输出 1 件 147,918 字节，少写 279,583 字节。另一份文件的恢复证据仍可用于判断重叠关系。

## 两次操作

下例同时查 ext4 和 PNG，只从已查明的空闲范围交付雕刻结果。仅雕刻时两份计划都去掉 `--driver ext4` 和 `--free-carves-only`。

```sh
dre plan --source "$IMAGE" --work "$WORK" --driver ext4 --driver png \
  --free-carves-only --save-index --report-only > inspect.json
dre run --plan inspect.json --approve "$INSPECT_ID"
dre query --work "$WORK" --job "$INSPECT_ID" --jsonl --limit 12
dre explain --work "$WORK" --job "$INSPECT_ID" --candidate "$ITEM"

dre plan --source "$IMAGE" --work "$WORK" --driver ext4 --driver png \
  --free-carves-only --from-index "$KEY" --candidate "$ITEM" --output "$OUT" > restore.json
dre run --plan restore.json --approve "$RESTORE_ID"
dre query --work "$WORK" --job "$RESTORE_ID" --stats
dre query --work "$WORK" --job "$RESTORE_ID" --jsonl --selected-only
```

- `INSPECT_ID` 和 `RESTORE_ID` 分别来自已审阅的计划。首次作业完成后取输出中的完整 `index_id` 作为 `KEY`。也可以在首次交付时保存索引。保持已批准的来源、视图、驱动、范围及工作根一致。
- `ITEM` 取自 JSONL 行的 `candidate_id`，或完整候选的 `id`。多个文件重复给出 `--candidate`。程序排序后绑定计划，最多 4,096 个，合计最多 256 KiB。重复、空值及非规范写法会被拒绝。Go 调用使用 `Request.FromIndex` 与 `Request.CandidateIDs`。
- 同一套流程可选混合索引中的文件系统对象或雕刻记录。只用文件系统驱动的清单和对象号仍按[原有规则](../SELECTION.md)处理。带雕刻的计划不接受 `--object`，不能边建索引边选取，也不能脱离索引按位置组合 ID 申请交付。

## 如何理解结果

只看本次选择时，用[选择结果分页](RU03-selected.md)保留每个已选候选的判定和回执数。

`+index-selection/1` 在[计划](../../internal/policy/selection.go)中绑定所选集合。执行和续跑时，先核验原作业、来源及[标记索引](../../internal/engine/discovery_index.go)。要求每个 ID 在原清单与重新枚举的清单中各出现一次。任一缺失或重复都拒绝整批。文件系统 ID 含驱动与文件身份摘要。雕刻 ID 含格式、逻辑起点和不含终点的结束位置，在绑定了 LVM 版本的视图上还含该版本。其他镜像可能有同样的格式和偏移，不能把 ID 当作跨镜像的内容指纹。

[交付检查](../../internal/catalog/index_selection.go)保留完整范围内的所有候选。目录依据、分配冲突、残片、嵌套关系、格式校验、全件摘要和同源去重继续起作用。

| 情形 | 结果 |
| --- | --- |
| 相同字节在两个不同的位置 | 只导出点选的位置。另一个位置即使摘要相同也不代替所选记录 |
| 只选内嵌文件，保留 `--outer-only` | 只看报告，不交付外层，也不放开内层 |
| 雕刻结果需通过同源文件交付 | 查看 `correlation.deliver_via`。只选雕刻记录时不交付另一 ID。需要该文件时明确选择对应 ID |
| 目标在报告中，当前授权或证据不足 | 仍保留判定，可能没有输出。对照候选、预估、回执和输出复读结果 |
| 只选一个不完整对象 | 仍需显式允许残片。已知缺口不补写，按可读逻辑区间交付 |
| 有摘要命中，命中项在选择范围外 | 可以计入已做的检查，不计入该选择的摘要命中数 |

`selection_excluded` 在候选、树目标和 JSONL 行表示本次未选，摘要和统计提供总数。该标志与内容判定分别计算，可能同时出现。零值省略。已选择也不等于已交付，最终以对应 ID 的回执为准。报告本身可能涉及未选对象，须按整次工作范围保护。若不能查看某一区域，先限定源视图的读取授权。点选只缩小交付、取样和逻辑流再检查范围。仍需完整来源核验、候选预算及必要的交叉判断。

## 专用实验机验证

[独立测试脚本](../../test/marker_selection.py)使用只读合成镜像，分别核对原件、每份输出的字节、回执、JSONL 和统计。两次调用使用不同计划。生产索引记录保持不变。

| 样本 | 验收结果 |
| --- | --- |
| 3 份相同 gzip，1 份嵌入 Lucene | 9 个选择计划，11 份输出共 8,989 字节。13 字节写出上限只作用于所选末项。另验 54 字节原件和 52 字节去零副本 |
| 取样和授权 | 3 次夹带未选 ID 的请求被拒绝且额度不变，随后正确取样 11 字节。12 种无效计划、2 个未列出的 ID 都没有导出 |
| ext4 存活文件、被删除文件及已占用区域 | 28 个计划，20 份输出共 2,860,842 字节。另验目录、内容摘要、命名、流检查和同源去重 |
| RAID5 缺一盘、RAID6 缺两盘，原卷与两个精简快照 | 12 份计划，18 份完整文件或片段共 1,579,542 字节。6 份遇到 73 字节缺口，只交付两侧。12 次跨版本及 12 次省略版本均被拒绝 |
| 工作记录与重开 | 12 种内部记录变化都被查询、统计和续跑拒绝。42 件中选 4 件，9 处中断后各续跑两次，均与 575,419 字节对照一致。5 处移走原索引都拒绝续跑 |

命令为 `DRE_RESTART_TEST="$restart" python3 test/marker_selection.py "$bin"`。可追加上版命令行程序，核实旧版拒绝新计划。还要运行 [Go 授权测试](../../internal/policy/index_selection_test.go)。未测客户介质、Windows 和 macOS 原生执行或商业工具差距。以上输出量没有换算成源读取量、耗时或模型费用。
