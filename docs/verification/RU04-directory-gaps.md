# RU04n　同一级目录缺名时，哪些文件值得一起核对

一个项目目录只剩编号时，可找到共享这个缺口的名称，分批核对资料清单和文件内容。目录页可能还存在，原名已经无法确认。不能把一个编号下的所有版本都认成同一个历史目录。

```sh
dre query --work "$WORK" --job "$ID" --directory-coverage --limit 8
dre query --work "$WORK" --job "$ID" --directory-tree --snapshot "$SNAP" \
  --hint-gap-target "$TARGET" --hint-gap-reason "$REASON" --hint-gap-object "$OBJECT" --limit 24
```

手里已有一条熟悉名称的 `entry_refs` 时，可直接[按引用查同组线索](RU04-directory-gap-reference.md)。

若缺口很多，第一步还能[分组翻页](RU04-directory-gap-pages.md)。第一步在[路径清点](RU04-directory-coverage.md)的 `gaps` 中选择一组。取顶层 `snapshot` 作为 SNAP，并把同一组中的 `target`、`reason`、`object` 分别代入 TARGET、REASON 和 OBJECT。第二步返回该组名称。使用 `next` 作为下页的 `--offset`，保留原来的摘要和筛选条件。若第一次清点已经限制文件类型或证据来源，第二步也应带上相同限制。

- 目标状态来自名称所指的记录，可为 allocated、deleted、untracked。目录页本身可为 active 或 released，和这里的目标状态分开。一个缺少名字的目录页本身不计入缺口的名称数。
- 接到根但缺名的条目按最近一级 `missing-name` 归组。断链先查停止原因，可为 missing-owner、missing-parent、cycle、conflict、depth、length。最后两项是显示限制。多个原因同时存在时，一条路径只进入一组。
- 只看 `--hint-under` 可能将不同缺口的后代一起选入。只看 `--hint-parent` 又可能漏掉多层子目录。按缺口查询时不会从占位文字反推编号。
- 需要复核一条名称时，取 `entry_refs` 中的编号，再用相同摘要查询[该条来源与父链](RU04-directory-entry.md)。筛选得到零行只说明本次查询无匹配。
- 条件也适用于 `--directory-coverage`，可进一步限定名称、类型或证据。Go 调用把三项写入 `DirectoryHintFilter` 的 `GapTarget`、`GapReason`、`GapObject`。已保存的作业须使用带摘要的 `QueryDirectorySnapshot` 或 `QueryDirectoryCoverage`。内存报告可直接使用 `BrowseDirectories`。

## 专用实验机对照

| 离线作业 | 全部树行 | 缺口组数 | 组内不同名称 | 组内观察次数 |
| --- | ---: | ---: | ---: | ---: |
| ext4 小目录 | 12 | 2 | 7 | 7 |
| ext4 历史 | 9 | 1 | 6 | 6 |
| XFS V4 稀疏目录 | 344 | 4 | 340 | 340 |

测试先保存旧版作业，移走输入和输出。按整棵诊断树独立查找缺名层级，再逐组分页比较名称、原始引用、目标分类和总数。另测 39 组无效条件、双成员条带续跑后的两种旧摘要查询、同名多条观察、目录页状态与目标状态不一致、冲突、循环和显示限制。在随机父链上同时检查分类总数与组内引用。

```sh
CGO_ENABLED=0 go test -count=1 -v -run '^(TestDirectoryGap|TestDirectoryCoverage)' ./pkg/dre
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzDirectoryCoverage$' -fuzztime=100000x -parallel=3 ./pkg/dre
python3 -u test/directory_gaps.py "$LAB/dre" "$LAB/prior"
```

仅复测当前程序时可省略最后一个参数。这些数字描述测试报告里的名称证据，不能推导原卷的恢复率。
