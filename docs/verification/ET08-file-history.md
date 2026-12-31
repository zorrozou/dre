# ET08w　保留父目录、只删除普通文件时，先核对旧文件名

在目录仍在使用而删除记录已不在当前目录页中时，普通恢复有时已经能读到日志线索。独立的目录诊断也需要让用户知道这些名称来自哪次提交、为何能对应到某一条释放记录。

[复查一次 2 KiB 样本失败](ET08-file-history-evidence.md)列出诊断方法和适用范围。下文对照仅为对应专项实测。

## 如何使用

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" --driver ext4 \
  --inspect-directories --directory-history --directory-file-history \
  --include-live-directories > "$PLAN"
dre run --plan "$PLAN" --approve "$ID"
dre query --work "$WORK" --job "$ID" --directory-coverage --hint-evidence journal --hint-kind file
dre query --work "$WORK" --job "$ID" --directory-tree --snapshot "$SNAP" \
  --hint-evidence journal --hint-kind file --hint-name-contains "$PART"
```

使用计划实际返回的 ID，经授权后再执行。SNAP 取自第三条命令的 `snapshot`。没有现存目录名的授权时省略 `--include-live-directories`，缺名层级继续显示编号。普通文件历史选项需要 `--directory-history`，计划追加 `directory-files/1` 并重新计算授权标识。默认入口和原有恢复方式不变。带新选项的作业须使用支持该能力的版本。

## 适用边界

- 首批支持内部日志、启用元数据校验和目录项类型、现存单块线性父目录。选该目录最后两份已记录的版本，须为相邻提交。核对每个版本的目录页、映射、父目录身份和目录项边界，最新版本还须与当前页及目录记录相符。
- 仅取旧页中的完整普通文件记录。名称或编号仍在新页、同一个编号对应多个名字、旧记录有多个硬链接、代次不明时不作此推断。只处理常规 extent 格式，暂不覆盖加密、内联和索引父目录里的此类文件。
- 检查两次提交各自的 inode 记录和分配图。旧记录有一个链接，新记录已经释放，代次和创建身份一致。逐一核对其后日志中的同一记录槽和分配位。当前释放记录必须与日志释放记录逐字节一致。
- 文件名观察 `file_release` 提供 `before_record`、`after_record`、`current_record`、`record_size` 和 `generation`。对应页的 `journal` 给出提交号、当前页编号和变化后的日志页位置。目录关系仍使用独立的 `release`。两者可以共用同一份日志页。
- [单条复查](RU04-directory-entry.md)或[批量复查](RU04-directory-batch.md)可查看来源。当前目录名称仅用于核对路径，历史上更高层可能已经改名。诊断不导出内容，不能据此认定内容完整，也不能把无匹配当作没有删除。

第三方驱动通过 [DirectoryFileHistorian](../../pkg/fsdriver/directory.go) 单独声明，并参考[仓库外示例](../../examples/directory/inspect_test.go)。`dre capabilities --details` 的 `directory_file_history` 指示支持情况。引擎分别检查作业授权和已保存的报告。

## 专用实验机实测

每种块大小各建立一份 64 MiB 的 ext4 镜像，先保存 73 个目录、145 个文件的原始名字节、文件编号和父编号，再保留目录、删除其中的文件。

| 每卷 | 原目录历史诊断中的旧文件名 | 增加文件历史 | 再采集现存目录名后与原清单相符的文件路径 | 普通恢复正文相符，前后两版 |
| --- | ---: | ---: | ---: | ---: |
| 1 KiB 块 | 0 | 145 | 145 | 145 / 145 |
| 2 KiB 块 | 0 | 145 | 145 | 145 / 145 |
| 4 KiB 块 | 0 | 145 | 145 | 145 / 145 |

普通恢复在旧版即能交付这批已知字节，路径仍标为待确认。新增收益是可以直接诊断这批旧名，逐件查看来源。未收取现存目录名时每卷保留 73 组缺口。

另造三份混合镜像，各有 3 个普通文件名和 1 个子目录旧名共用一页日志。核对非法 UTF-8 原始名、中文名、硬链接、重命名及同名替换。4 KiB 样本上做 12 组缺失和冲突验证，包括提交损坏、日志页缺口、分配图不符、记录代次和链接数不符。只改变一条文件身份时，另外 144 个名字仍保留。检查七种错误计划、旧授权、错误检查点、恢复执行和数量上限。

```sh
CGO_ENABLED=0 go test -count=1 -run '^(TestDirectoryFileHistory|FuzzDirectoryFileHistory)' ./internal/engine ./internal/fs/ext4
python3 -u test/directory_file_history.py "$LAB/dre" "$LAB/prior"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzDirectoryFileHistoryFilter$' -fuzztime=100000x -parallel=3 ./internal/fs/ext4
```

省略旧程序时只核对当前程序和删除前记录。测试在专用实验机的私有挂载空间创建临时镜像，不能在待恢复源盘上造样。
