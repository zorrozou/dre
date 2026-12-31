# RU03i　跨作业按文件名、后缀和大小找版本

用户可能只记得报表名里有“月报”，大小至少 1 MiB，原来存在某个快照。已有一到八份完成的文件系统作业时，可以先只查各作业匹配数量，再逐页核对候选与回执。这一步只读取工作目录中的记录，不访问镜像或交付目录，也不会批准新的恢复。

```sh
dre versions --work "$work" --job "$first" --job "$second" \
  --contains 月报 --suffix .xlsx --ignore-case --min-size 1048576 --summary

dre versions --work "$work" --job "$first@$first_seal" --job "$second@$second_seal" \
  --contains 月报 --suffix .xlsx --ignore-case --min-size 1048576 --limit 16

dre versions --work "$work" --job "$first@$first_seal" \
  --directory archive --name 报告.txt --status live --stream=
```

第二步使用第一步 `sources[].snapshot` 给出的每个检查点摘要，顺序和条件保持一致。翻页时把响应里的 `next` 传给 `--offset`。默认每页 16 条，最多 64 条。最多 8 个作业。任一指定摘要已经变化则整次查询失败。保留旧的[按路径和对象号查询](SN01-versions.md)。

| 条件 | 语义 |
|---|---|
| `--name` | 精确匹配文件名末段。不能和子串或后缀同时使用 |
| `--contains`、`--suffix` | 可以单独或同时指定。只按字面匹配，不展开星号或正则表达式 |
| `--folder-contains` | 匹配[任一上级目录名中的字面片段](RU04-folder-find.md)。不会匹配文件名末段。 |
| `--ignore-case` | 对以上文件名与目录片段条件使用 Unicode 简单大小写折叠。保留原始拼写，不做规范化 |
| `--directory` | 在原作业允许的路径中再取指定目录及其后代。精确且区分大小写，`docs` 不匹配 `docs2` |
| `--min-size`、`--max-size` | 含上下界的逻辑文件或流字节数。可单独使用。`--max-size 0` 专查零长度。片段实际交付大小另见 `delivery` |
| `--driver`、`--status`、`--stream` | 保留原过滤语义。流名区分大小写，空字符串只选未命名流 |

Go 使用 [`dre.VersionQuery`](../../pkg/dre/versions.go) 的 [`Match *dre.FileMatch`](../../pkg/dre/file_match.go)。最小和最大值用指针区分未设置与零。不与 `Paths`、`Object`、`Volume` 或 `Generation` 组合。只查询已完成的文件系统任务，含可查询的部分完成记录。找不到名字时，使用单独的对象号或未定位候选查询。

只需挑选候选时可用[精简输出与计量](RU03-brief.md)。

## 怎么看结果

- 名字要有原驱动确认的路径依据。不会把缺失祖先、隐藏层、提示名称或雕刻结果补成已确认路径。原计划未包含存活文件、明确排除候选或只选择其他目录时，不会通过搜索扩大范围。
- 同一候选的多个匹配硬链接只占一行。先匹配再截断，每行最多显示 16 个别名和 16 KiB 名字，超限标成 `paths_truncated`。可以用更具体的条件缩小范围。流和版本保持独立。
- `rows` 为匹配候选数，`whole` 只计已验证的整件交付，`contents` 按整件长度和摘要分组。列表、预估和部分交付不会增加整件数。结果顺序不代表版本先后。该查询仍需读取和检查所选作业记录，不是磁盘上的新名字索引。

新增驱动请按[全部驱动的查找验收](RU03-find-matrix.md)登记原件和别名。

## 实验记录

指定 Linux 实验机上使用受控合成样本。Go 库与 CLI 对空文件、硬链接和大小限制逐项比对，另对 Unicode 折叠运行 200,000 次变异。

- [8 份离线作业](../../test/versions.py)包含同号改写、未交付清单、目录限制、硬链接、同内容独立文件和缺 73 字节的原件。只记得名字 `report` 时找出 6 行、4 个整件、2 种内容。以 1、2、5、64 为页长结果相同。拒绝 21 个错误参数或过期摘要。
- [三种文件系统](../../test/versionmatrix.py)覆盖 ext4 两份内容、NTFS 三个时点的两个名字和两个流、XFS 两份含 172 个名字和 40 个稀疏区间的实例。对照完整路径、大小、交付摘要和授权子树。
- [六个 LVM 视图](../../test/versionlvm.py)中，4 个匹配，含 3 个快照内的存活文件。另两份记录路径未确认，不进入搜索。
