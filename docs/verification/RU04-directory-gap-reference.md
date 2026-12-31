# RU04p　从一条熟悉的名称查找同一处缺失的目录线索

记得一个文件名，找到了它的诊断行，但不知道上级原名时，可以查出哪些名称与它在同一处断开。适用于查看相关线索、寻找旁证和安排复核顺序。同组可以跨越多个下级目录，不能直接当成同一原始目录的清单。

## 按已知名称查

```sh
dre query --work "$WORK" --job "$ID" --directory-tree --with-snapshot \
  --hint-name-contains "$PART" --limit 8
dre query --work "$WORK" --job "$ID" --directory-coverage --snapshot "$SNAP" \
  --hint-gap-of "$REF" --limit 1
dre query --work "$WORK" --job "$ID" --directory-tree --snapshot "$SNAP" \
  --hint-gap-of "$REF" --hint-kind file --limit 24
```

在第一条结果中核对对象编号、已知的上级和路径提示。用顶层的 `snapshot` 作为 SNAP，取选中行的 `entry_refs` 中的一个数作为 REF。编号从 0 开始，和行号、目录页号、文件编号分开。只想看文件时可以直接执行第三条。用 `--directory-entry` 可以查看原始观察和父链。

- 与[显式指定分组](RU04-directory-gaps.md)相同，按名称所指记录的状态、断开原因和对应对象编号选择一组。先在整棵树里定位，再应用其他筛选条件。两种分组方式不可混用。已知组键时可以直接使用原来的三个字段。
- 路径完整时没有这一组线索，查询返回零行。摘要不符、编号超出范围、参数重复或有冲突时拒绝查询。作业续跑后须重新核对快照和引用。快照用来确认查询的是同一份记录，不能扩大读取权限。
- Go 调用时把引用地址传给 `DirectoryHintFilter.GapOf`，使用 `QueryDirectorySnapshot` 或 `QueryDirectoryCoverage` 并指定摘要。未指定字段表示不按引用筛选。仅在已有的诊断范围内查找，不能据此读取或导出内容。

## 与显式查组对照

专用 Linux 实验机独立生成镜像，在源镜像和输出目录移开后查询。分别选择每组示例和编号最大的观察，二者相同时只查一次。比较使用不同页长的完整行集、未分页统计和限制为文件后的结果。

| 作业 | 缺口组 | 组内名称 | 独立查询的引用数 |
| --- | ---: | ---: | ---: |
| ext4 小目录 | 2 | 7 | 3 |
| ext4 目录历史 | 1 | 6 | 2 |
| XFS V4 稀疏目录 | 4 | 340 | 8 |

另在 292 个已连到根的名称中查首尾引用，两次均不匹配任何缺口。双成员条带上的诊断续跑后，两种旧摘要查询均拒绝。重新获取摘要后结果与续跑前一致。还检查 35 组错误输入、同名重复观察、目录页与名称目标状态不同、父链循环、冲突、深度、单路径长度和整树 32 MiB 上限。用独立的父链计算核对随机输入。

## 只知道引用，想查同组统计时，能少读多少文本

取有 73 组缺口的 ext4 镜像。已知作业、快照和一条引用，需要获取这一组的数量、分类和示例。旧流程先查单条证据，从最近的缺名上级和目标状态形成组键，再查分组统计。新流程按引用直接取相同统计。两种流程的统计回复逐字节相同。

| 六次独立作业 | 旧流程两次回复合计 | 按引用一次回复 |
| --- | --- | --- |
| 前三次 | 643、643、647 | 280、280、282 |
| 后三次 | 624、633、639 | 271、275、278 |
| 中位数 | 641 | 279 |

中位数减少约 56.47%。使用离线 `o200k_base` 统计 CLI 回复，不调用模型。未计获取初始引用的操作、模型输入、推理、缓存或服务费用。如果原流程已经拿到组键，或者仍需查看单条证据，不应估算这部分节约。

```sh
CGO_ENABLED=0 go test -count=1 -run '^(TestDirectoryWalkBudget|TestDirectoryGap|TestDirectoryCoverage)' ./pkg/dre
python3 -u test/directory_gap_reference.py "$LAB/dre" "$LAB/prior"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzDirectoryCoverage$' -fuzztime=100000x -parallel=3 ./pkg/dre
python3 -u test/directory_gap_reference.py "$LAB/dre" "$LAB/prior" --tokens
```

可省略旧版程序路径。最后一项使用预先校验过的本地词表，每次执行生成三份作业。作业摘要等字段的变化会影响分词数量。
