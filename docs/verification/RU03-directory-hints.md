# RU03l　离线按原始名字、编号或证据筛选目录诊断树

已做过 [ext4 目录诊断](ET08-directories.md)或 [XFS V4 目录观察](XF07-v4-slots.md)，后来只记起文件叫 `member.dat`。可以直接在保存的作业上查，原卷与输出均可离线。

```sh
dre query --work "$WORK" --job "$ID" --directory-tree --hint-name member.dat
dre query --work "$WORK" --job "$ID" --directory-tree --hint-name member.dat --hint-parent "$PARENT"
dre query --work "$WORK" --job "$ID" --directory-tree --hint-name-hex ff2d6f6c64
dre query --work "$WORK" --job "$ID" --directory-tree --hint-evidence journal --hint-state released
dre query --work "$WORK" --job "$ID" --directory-tree --hint-name-source generated --summary
```

在 ext4 上保留父目录而只删除文件时，可在规划时单独启用[普通文件旧名检查](ET08-file-history.md)。

只需要现存目录名时，可以[缩小目录诊断的名称范围](RU04-directory-parents.md)。规划时单独选择，无法在离线查询时补采。

先[按证据种类清点完整父链、缺名和断开的位置](RU04-directory-coverage.md)，再按代表编号核对各级来源，或[查看同组名称](RU04-directory-gaps.md)。

准备翻页或记录编号时，先[固定目录检查点](RU04-directory-snapshot.md)，防止续跑后误用原来的编号。

三份同名文件都可能叫 `member.dat`。先核对每行的父编号，再缩小范围。查一个编号时可以看到多个别名。未找到仅表示这次采集的目录证据中没有符合条件的行。如果原作业为部分结果，筛选不会改变它的状态。

[五种规模的回复量对照](BM03-directory-replies.md)同时列出完整翻页、引擎查询和已有本地脚本三种情况。

## 规则

| 参数 | 匹配内容 |
|---|---|
| `--hint-name` | 单个 UTF-8 文件名或目录名的原始字节，区分大小写，不做 Unicode 规范化 |
| `--hint-name-contains`、`--hint-folder-contains` | [名称或上级目录名的字面片段](RU04-diagnostic-name-search.md)，按原始字节区分大小写。 |
| `--hint-name-hex` | 单个原名的十六进制字节，允许大小写，适用于非 UTF-8。两个名字参数只能选一个 |
| `--hint-object`、`--hint-parent` | 行上的对象编号与直接父编号。不能把别处的同名项当成同一对象 |
| `--hint-under`、`--hint-chain` | [任一上级目录页编号，或诊断路径的状态](RU04-diagnostic-subtree.md)。可与直接父编号组合。 |
| `--hint-kind` | `directory`、`file` 或 `unknown`，未记录类型的残留名计入 `unknown_names` |
| `--hint-state` | 目录页用 `active`、`released`。单独的目录项用 `allocated`、`deleted`。已单独选择[缺记录旧名诊断](XF07-v4-untracked.md)时还有 `untracked` |
| `--hint-name-source` | `root`、`observed`、`generated`、`conflict` |
| `--hint-evidence` | 至少一条直接支持该行的记录来自 `row`、`slack` 或 `journal`。祖先的日志证据不算该行的来源 |

各项须同时满足。名字只能匹配实际记录的名字节，不能靠自动代号或显示替代符认定。生成名字可用 `--hint-name-source generated` 查询。名称和证据条件必须在同一条记录上成立。行中保留全部关联引用，便于继续核对。命中只缩小返回范围，原始报告仍可能包含其他名字。

[命令行](../../cmd/dre/hints.go)和[Go 接口](../../pkg/dre/directory_filter.go)使用同一个筛选器。示例中的 `ctx`、`work` 和 `id` 来自调用方。

```go
page, err := dre.QueryDirectoryTree(ctx, work, id, dre.DirectoryTreeQuery{
    Filter: &dre.DirectoryHintFilter{Name: "member.dat", Kind: "file"},
    Limit:  64,
})
```

先校验原始记录、处理冲突和缺失父链，再筛选、稳定排序并分页。默认每页 64 条，最多 256 条。带条件时 `source_rows` 是完整树行数，`rows` 是筛选命中总行数，其他统计按这些行及其所有引用计算。`next` 是筛选结果内的下个偏移。使用 `--summary` 时不同时指定分页范围。未筛选的返回格式保持不变。

这是读取保存证据的接口。不会重新扫描源、读取输出、授予文件所有权、修改作业或选中待交付文件。查询仍在内存中检查全部记录。减少回复文本不等于降低最初扫描的读取量。

## 验证

[离线对照](../../test/directory_hints.py)在制卷作业完成后移走源和输出。以完整树与原始目录记录独立筛选的结果为准，检查命中、无命中、排序、分页、摘要、关联引用和文件状态。三个 14 行目录各 11 组。另一个 714 行目录有 7 组，其中三个同名文件位于三个父目录下。18 项不合法的条件和 13 项模式组合均拒绝，标准输出为空。查询前后核对作业文件标识、摘要及修改时间。

[库级测试](../../pkg/dre/directory_filter_test.go)另核对父链环、冲突、重复记录、原始名与替代标签同形、筛选范围外的损坏和随机名字节。运行 `python3 test/directory_hints.py <程序> [前版程序]` 可在同一检查点逐字节比较未筛选分页结果。
