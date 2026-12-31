# RU04e　只记得项目目录里有哪几个字

同名文件散在不同年度或项目下，不必先取得完整路径。对已结束的文件系统作业，使用 `dre versions --folder-contains` 查询已经确认的目录，按文件名、后缀、大小及版本条件进一步筛选。只读取保存的检查点，不打开源卷或交付文件。

```sh
dre versions --work "$WORK" --job "$JOB" --folder-contains 北区 --summary

dre versions --work "$WORK" --job "$JOB@$SEAL" \
  --folder-contains 北区 --suffix .xlsx --ignore-case --brief --limit 16
```

第二条命令把第一条返回的检查点摘要填入 `SEAL` 并缩小文件范围。以第二条自己的 `rows` 为筛选后总数。翻页时保持条件和摘要不变，把 `next` 传给 `--offset`。需要完整对象、回执文件名和整件摘要时去掉 `--brief`。

## 怎么读结果

- `--folder-contains` 在已确认路径的任意上级目录名中匹配字面片段。例如 `合同/北区三期/核算/清单.xlsx` 匹配“北区”，仅文件名含“北区”的文件不会匹配。不能跨分隔符。目录片段不得包含斜杠、反斜杠或冒号。
- 可与[文件名及大小](RU03-find.md)条件组合。`--ignore-case` 只影响字面目录片段和文件名的 Unicode 简单折叠。精确的 `--directory` 和原计划的目录边界仍区分大小写。两组限制同时生效。
- 归属不明、已隐藏或仅有名称线索的记录不会升级为确认路径。未命中时还可查看 `dre query --work "$WORK" --job "$JOB" --tree --unplaced`，已有目录诊断作业可单独[查父目录号和名称证据](RU03-directory-hints.md)。
- 只保留同一候选上匹配的别名，每行最多 16 个、合计最多 16 KiB，`paths_truncated` 表示还有未展示的匹配。各流及各作业独立计数。`whole` 只表示记录里已验证过的整件交付。清单命中不会增加整件数。
- Go 入口为 [dre.QueryVersions](../../pkg/dre/versions.go)，把 [FileMatch.FolderContains](../../pkg/dre/file_match.go) 放在 `VersionQuery.Match` 中。不能和逐条路径、对象号、卷号或代数条件混用。对每次查询仍需复核所选作业。

## 具体能少传多少

在专用测试机上分别生成五组 ext4 卷，放入同名的 `report.csv`，目录由项目、区域和归档层级组成。移开源镜像后，比较两种查法。第一种只给文件名，需要取回同名清单后判断目录。第二种再给出“North”这一段目录名。两边都使用 `--brief` 和 64 行分页，取完所有匹配，验证得到相同的路径、候选编号和逻辑大小。

| 同名记录 | 目标 | 页数变化 | 仅文件名 | 加目录片段 | 回复减少 | 另行筛选后仅传三列 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 1 | 1 → 1 | 348 | 348 | 0.00% | 56 |
| 16 | 3 | 1 → 1 | 2,637 | 655 | 75.16% | 167 |
| 96 | 3 | 2 → 1 | 15,031 | 662 | 95.60% | 170 |
| 512 | 3 | 8 → 1 | 79,676 | 657 | 99.18% | 165 |
| 130 | 65 | 3 → 2 | 20,406 | 10,309 | 49.48% | 3,486 |

后三个计数列使用离线 `o200k_base`，每组独立运行三轮取中位数，减少比例根据两列中位数计算。最后一列把已经筛完的路径、候选编号和大小编码为紧凑数组，省略了来源、版本和交付状态。它表示已有程序能代为筛选时可达到的短回复。测试未调用模型，不含命令、模型思考、输入上下文、额外摘要或最终回读。不能据此推算完整恢复单费用或认定查询时间同比下降。

## 复核

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestFolderContains' ./pkg/dre
python3 -u test/folder_find.py "$LAB/dre"
python3 -u test/versionmatrix.py "$LAB/dre"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzFolderContains$' -fuzztime=100000x -parallel=3 ./pkg/dre
```

[离线对照](../../test/folder_find.py)支持在上述第一条 Python 命令末尾附加旧二进制或 `--tokens`。后者需要已缓存词表的 tiktoken 0.12.0，禁止联网回退。四份作业含目录限制、硬链接、清单及估算。特定片段返回三行，仅一行有整件回执。11 个错误条件或过期摘要无结果输出。查询前后核对工作区不变。

[字面匹配](../../pkg/dre/folder_match_test.go)覆盖 360 组和 10 万次随机输入，另测隐藏链接、越界路径和别名上限。[多卷对照](../../test/versionmatrix.py)覆盖 ext4、NTFS 多流和 XFS 多别名。匹配到的内容与精确路径对照，原任务之外的另一目录不能通过片段查到。
