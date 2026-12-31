# RU04j　复查一条目录线索是怎么拼出来的

三份 `member.dat` 分别来自不同的旧目录。先用记得的上级名字缩小范围，再看文件名、目录页和上级名称来自哪些记录。

```sh
dre query --work "$WORK" --job "$ID" --directory-tree --with-snapshot \
  --hint-name member.dat --hint-folder-contains oved-1
dre query --work "$WORK" --job "$ID" --directory-entry "$REF" --snapshot "$SNAP"
```

从第一条结果的目标行选一个 `entry_refs` 值作为 `REF`，用同一回复中的 `snapshot` 作为 `SNAP`。从零开始，编号可以为 0。请勿使用行号、`page_refs` 或 inode 编号代替。有多个引用时，分别查看每个引用。引用表示一次观察，同一行可以同时有当前记录和旧痕迹。没有 `entry_refs` 的目录只保留了目录页，不能凭空生成名称记录。

需要比较多个编号时，可以在[同一份检查点上批量查询](RU04-directory-batch.md)。

## 按证据复核

1. `entry` 是原始的目录观察。核对 `name_hex`、`target`、`evidence`、`page` 和 `offset`。显示名可能因不适合直接显示而被改写。弱线索的 `slot.untracked_record` 仅是推算地址，禁止用它读取数据。
2. `page` 记录命名这项的目录页、范围及校验情况。偏移相对于被检查的逻辑数据成员。世代属于目录页的所有者。引用日志时保留日志序号及移除序号。完整索引和映射仍在作业里。
3. `ancestors` 由近到远。每层的 `parent_page` 指向记录父编号的目录页。可辨认名称时，`name` 给出该名字所在的另一条目录观察。多条等价记录以第一条为代表，`observations` 保留条数，不推断先后。可以将对应的 `entry_ref` 代入第二条命令继续核对。
4. `chain` 和 [树筛选](RU04-diagnostic-subtree.md)一致。路径可能完整接到根（rooted）、中间缺名（gapped）或无法连到根（detached）。即使路径接到根，也可能涉及旧版本、目录移动和编号复用。始终返回 `diagnostic_only: true`。

| `stop` | 解释 |
| --- | --- |
| root | 已到自指且处于活动状态的根。仍须检查中途是否缺名 |
| missing-owner | 有父编号，报告里缺少相应目录页 |
| missing-parent | 目录存在，读不到下一层父编号 |
| conflict | 同一目录的命名、父编号、世代或状态冲突。保留占位符，不选任一路径 |
| cycle | 遇到已经访问过的编号 |
| depth 或 length | 达到 128 层父链或 4096 字节显示路径的边界。不输出边界之外的名字 |

`stop_object` 在有冲突、缺少目录、出现环或触及限制时给出所在编号。Go 调用为 `dre.QueryDirectoryEntry(ctx, work, id, pin, index)` 或同名的 Engine 方法。需要来自[同一检查点](RU04-directory-snapshot.md)的非空标识。与树浏览共用一次有界父链遍历。即使已命中仍检查整份目录树，其他行的结构错误或超出总预算都会中止。

## 复测

- ext4 的 1、2、4 KiB 块样本各逐条核对 11 条名称，8 条有缺名上级。包含中文字节和非 UTF-8 字节。历史样本有 756 条观察，跟踪 `archive/removed-1/member.dat` 的三层父链（含根），再从上级名称定位旧日志页及移除记录。
- XFS V4 使用 [稀疏目录与缺失记录的名称](XF07-v4-untracked.md)。允许与禁止现存名分别抽查 217 条弱线索的首尾各两条，并各检查 4 条删除线索。未获现存名字授权时保留缺名标记。
- GPT 双成员条带核对分区编号及续跑后旧标识失效。拒绝 26 组参数错误。Go 测试独立覆盖缺失父页、冲突、重复观察、环、两种上限和取消。随机测试用另写的整型父链计算核对停止原因和显示路径。

### 只查一个名称时，AI 需要读多少文本

同一历史样本，先筛选上级片段 `oved-1` 和名称片段 `ember.d`，再询问这一条的原名字节、所属页和上级来源。用离线 tiktoken 0.12.0 的 o200k_base 统计工具回复。每组新建一次作业。为了复现实测，第一步与上面示例的完整文件名筛选略有不同。

| 返回给调用者的内容 | 第一次 | 第二次 | 第三次 | 中位数 |
| --- | ---: | ---: | ---: | ---: |
| 第一步，返回选中行和检查点 | 164 | 160 | 165 | 164 |
| 第二步，完整报告的默认 JSON | 202,049 | 202,056 | 202,058 | 202,056 |
| 第二步，完整报告改为紧凑 JSON | 172,423 | 172,430 | 172,432 | 172,430 |
| 第二步，按引用仅返回所需证据 | 396 | 391 | 397 | 396 |
| 两步合计，紧凑整份 | 172,587 | 172,590 | 172,597 | 172,590 |
| 两步合计，按引用查询 | 560 | 551 | 562 | 560 |

两个步骤逐次相加再取中位数。对照发送整份紧凑报告，工具回复的中位数少 172,030 个 token。差异来自只传递所需字段。若已有脚本同样只返回目标证据，不能假设存在相同节省。表内未计模型请求、推理、工具说明、缓存和后续查询。没有调用模型，也没有测量账单。每次查询仍需在本机加载和检查完整状态。

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^(TestDirectoryEntry|FuzzDirectoryEntry)' ./pkg/dre
python3 -u test/directory_entry.py "$LAB/dre"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzDirectoryEntry$' -fuzztime=100000x -parallel=3 ./pkg/dre
python3 -u test/directory_entry.py "$LAB/dre" --tokens
```

第一条 Python 命令可附上一版程序路径做对照。最后一条另需实验机已缓存的词表。
