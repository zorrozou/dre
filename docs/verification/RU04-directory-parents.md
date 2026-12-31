# RU04l　保留删除线索，另取现存的目录名

需要追查已删除的 `catalog/north/invoice-007.csv`，现存的普通文件有几万份。只查看删除记录会失去一部分父目录名。把普通现存文件名也放进来又可能超出报告上限。此时可在规划时单独选择 `--include-live-directories`。

| 检查范围 | 用途 |
| --- | --- |
| `--inspect-directories` | 默认仅保留符合条件的删除线索和相关目录页 |
| 另选 `--include-live-directories` | 允许增加活动目录页中指向现存目录的普通目录项。保留默认允许的删除线索 |
| 改选 `--include-live` | 授权更广，包括支持范围内的现存普通文件名。仍受驱动、预算和证据限制 |

后两个开关互斥。设置新选项时必须执行目录诊断。不能通过更改查询条件或复用另一份计划的授权扩大采集范围。此选项限制报告收录的目录项，驱动解析目录页时仍能接触同一页中的其他名字。删除线索中也可能有敏感名称，请保护工作目录和查询结果。

## 操作示例

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver xfs --method v4-owners --inspect-directories \
  --include-live-directories > "$PLAN"
dre run --plan "$PLAN" --approve "$ID"
dre query --work "$WORK" --job "$ID" --directory-tree --with-snapshot \
  --hint-name invoice-007.csv --hint-folder-contains north --hint-state deleted
```

`ID` 使用审核过的计划编号。源卷和工作区、输出目录分开。诊断不向输出目录交付文件。用[单条](RU04-directory-entry.md)或[批量](RU04-directory-batch.md)查询复核出处。若没有匹配，去掉上级名称筛选并区分缺名与父链断开。

- ext4 的默认目录诊断可使用此选项。有单独的历史证据授权时，可同时使用 `--directory-history`。不能把日志中的旧目录名当成当前目录项。
- XFS V4 显式选 `v4-owners`，或单独选择允许 [untracked 弱线索](XF07-v4-untracked.md)的 `v4-released-names`。仍要求完整的分配和归属核对。两种方法都不检查文件正文，报告仍为 partial。
- `dre capabilities --details` 中 `live_directories` 表示默认方法，`live_directory_methods` 列出必须单独选择的方法。第三方实现需要 [DirectoryParentInspector](../../pkg/fsdriver/directory.go)。参考[独立模块及负例](../../examples/directory/inspect_test.go)。驱动在计入候选预算前过滤。引擎在保存以及带检查点的查询中核对类型、页和证据。不会将新请求降级成普通全量采集。
- 请求字段为 `IncludeLiveDirectories`。只有新计划增加 `directory-parents/1`，旧请求省略该零值。授权仍独立绑定计划。

## 专用 Linux 实验机对照

| 用例 | 实验结果 |
| --- | --- |
| 两个大目录各 17,500 个普通文件，另外各建 24 份 CSV，各删 2 份 | 两版的全量模式在 32,768 项上限下均返回预算不足。新选项收录 210 个目录页、3 个现存目录名、4 条删除线索。35,044 个现存普通文件名未进入目录项。分别用删除前记录和 `xfs_db` 核对同名文件的路径及编号 |
| 单个 XFS V4 大目录 | 全量方法已经省略超大目录中的 35,000 个普通名字。新选项进一步将其子目录中的 44 个普通现存名排除。名称观察从 51 条降到 7 条，保留 4 条删除记录 |
| 具有目录空洞和弱线索的 XFS V4 | 387 条变成 343 条。3 个现存目录名、123 条删除观察和 217 条未跟踪名称分别核对。按每页 32 行分页查阅有完整父链的删除观察 |
| ext4 历史目录 | 756 条名称变为 8 条。3 条旧目录名及其下各一份 `member.dat`，加上 2 条现存目录名。总预算 270 项可完成，269 项拒绝，全量收录用 270 项也拒绝 |
| ext4 的 1、2、4 KiB 块 | 三份卷各 11 条变为 9 条，2 个现存目录名。仍有上级缺名，不能仅凭这个选项补出完整路径 |
| 异常和恢复 | 8 种错误计划、2 种误用授权、核对重算摘要后的矛盾报告和续跑。四路条带起点偏移 513 字节，分别在创建和完成时中断，每处续跑两次 |

这些是名称和页的数量。每条记录只是当次目录观察，无法据此推断用户原始文件数量、文件版本、内容完整性或其他盘的成功率。并未扩大单份报告的大小和条目上限。

```sh
CGO_ENABLED=0 go test -count=1 -run '^TestDirectoryParents' ./examples/directory ./internal/engine
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
DRE_RESTART_TEST="$LAB/restart" python3 -u test/directory_parents.py "$LAB/dre"
python3 test/capabilities.py "$LAB/dre"
sh scripts/verify-driver.sh
```

第一条 Python 命令可另附前一个可执行文件路径，复测原先较宽的采集范围。测试由专用实验机使用私有挂载生成镜像。
