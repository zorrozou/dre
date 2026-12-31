# RU04o　按缺口分组翻页，查到最后一组

```sh
dre query --work "$WORK" --job "$ID" --directory-coverage --limit 32
dre query --work "$WORK" --job "$ID" --directory-coverage --snapshot "$SNAP" --limit 32 --offset 32
dre query --work "$WORK" --job "$ID" --directory-coverage --snapshot "$SNAP" --limit 32 --offset 64
```

取第一条的 `snapshot` 代入 SNAP。查看的是[目录名称证据](RU04-directory-coverage.md)。每页的 `gap_groups` 为满足条件的全部缺口组数，`gaps` 只列出这一页。上面三页能查完 73 组缺口，分别返回 32、32、9 组。

- 每次以已读组数作为下一次 `--offset`。保持筛选条件和摘要不变。每页允许 1 到 32 组。明确指定偏移时应同时给出 `--snapshot` 和 `--limit`。不取明细时可以只查总数。
- 偏移达到或超过总数时，仍返回分类和总数。单条、批查和树行有各自的编号或分页规则。选中一组后，按[查看组内名称](RU04-directory-gaps.md)的步骤重新从该组第一行查起。
- Go 调用使用 `DirectoryCoverageQuery.Offset`。非零偏移需要非空摘要和正的页长。续跑后原摘要失效，应从新作业的首组重新查询。

## 对照删除前清单

专用 Linux 实验机在私有挂载空间建立 64 MiB 临时 ext4 文件系统。保留 73 个上级目录，在每个上级内建立一个同名子目录，分别放入 1 至 3 个文件。记录 inode、父 inode 和原始名字节。提交后再删除 145 个文件和 73 个子目录。

| 所选目录证据 | 观察到的名称 | 缺口组 | 能复核的信息 |
| --- | ---: | ---: | --- |
| 删除记录 | 145 | 73 | 每个文件所在的已释放目录编号 |
| 另查已提交的目录历史 | 218 | 73 | 多出 73 个子目录名，缺口移到更高一层 |
| 再允许读现存目录名 | 292 | 0 | 比对全部 145 条文件路径，另含 73 个子目录、73 个上级和一个格式化自带目录 |

1、2、4 KiB 三档块大小分别造样，在每档上核对完整结果。用 7 和 32 两个页长依次遍历，检查并列时的顺序、最后一组里的每条引用、超出范围的偏移、限定文件类型后重算的总数和缺少检查点时的拒绝结果。另用 257 组等量的内存报告验证排序和最大整数偏移。

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^TestCoverageGapPages' ./pkg/dre
python3 -u test/directory_gap_pages.py "$LAB/dre" "$LAB/prior"
```

第二个程序参数可省略。统计仅指这三份合成样本的名称和路径。未检查恢复出的文件字节。只删普通文件而保留直接父目录时，可另查[普通文件旧名证据](ET08-file-history.md)。
