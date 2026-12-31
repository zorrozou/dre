# RU04g　父目录缺名时如何追查多层线索

一条旧名称可能只剩直接父编号，或者只能在目录页中找到一个更高层的编号。此前用 `--hint-parent` 只查直属项。现在可用 `--hint-under` 查看这个编号下的多层目录证据，即使该目录已没有原名。此查询针对[保存的目录诊断](RU03-directory-hints.md)。已完成交付的整件另用[按目录浏览](RU04-folders.md)。

```sh
dre query --work "$WORK" --job "$JOB" --directory-tree --hint-name member.dat
dre query --work "$WORK" --job "$JOB" --directory-tree --hint-under "$ID" --summary
dre query --work "$WORK" --job "$JOB" --directory-tree --hint-under "$ID" \
  --hint-chain gapped --hint-state deleted --limit 32
dre query --work "$WORK" --job "$JOB" --directory-tree --hint-chain detached
```

先看同名记录的 `parent`、目录页的 `object` 和证据引用，再把要追查的目录编号填入 `ID`。如果编号仅在一条名称记录上出现，找不到相应的目录页，先查直接父项。区分三种情况。

| `--hint-chain` | 含义 |
| --- | --- |
| `rooted` | 在检查范围内可接至当前根，且报告中的这条路径没有生成的目录占位符。包括根本身。历史归属仍需核对。 |
| `gapped` | 接到当前根，路径中至少有一层目录使用生成名，可能就是该目录本身。 |
| `detached` | 不能一路接到根。可能缺页、有冲突或环，或到达深度、长度边界。仍可保留局部名称。 |

以上只区分诊断路径。即使每一级都有原始名字节，也可能是旧目录和当前目录的组合。名称显示可能经转义，真实名字节仍以 `entry_refs` 引用的记录为准。三种状态都不授予读取原文件或导出的权限。

## 规则

- `--hint-under` 匹配上级目录页的对象编号，包含子孙，不含该目录页本身。可以用编号查询缺名但确有目录页的节点。不解析显示路径，不把自动生成的文字当作原名。当前行及祖先页经过完整冲突解析后才筛选。冲突节点本身不作锚点，遇到环不按上级查询命中。
- 最多追踪 128 个上级，显示路径最多 4,096 字节。未到达的编号不计入范围。若更远处的父页缺失，仍可用已观察到的局部编号查询，显示为 `detached`。目录项自身的 `--hint-name-source` 与整条链的状态独立。
- 可同时用 `--hint-parent`、`--hint-object`、`--hint-name-hex`、`--hint-kind`、`--hint-state` 以及 `--hint-evidence`。证据条件仍核对该行自身的引用。原始作业状态、排序、引用和分页语义不变。统计行数包含目录页和已观察到的各个别名，不能当作恢复份数。
- [Go 筛选条件](../../pkg/dre/directory_filter.go)使用 `DirectoryHintFilter.Under` 和 `Chain`。可传入 [QueryDirectoryTree 或 BrowseDirectories](../../pkg/dre/directory.go)。出错时丢弃结果。调整了损坏记录的错误返回，避免附带未经完整校验的观察数。

## 实测

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectoryScope' ./pkg/dre
python3 -u test/directory_scope.py "$LAB/dre"
python3 -u test/xfs_v4_catalog.py "$LAB/dre"
CGO_ENABLED=0 go test -run '^$' -fuzz '^FuzzDirectoryScope$' -fuzztime=100000x -parallel=3 ./pkg/dre
```

- [ext4 对照](../../test/directory_scope.py)用 Linux 在删除前保存父编号。1、2、4 KiB 三组各 14 行，4 行可接到根且无占位符，10 行接到根但有缺名。按缺名目录编号找出下两层包含非 UTF-8 原名的记录。另一组 714 行含三个不同父目录下的同名文件，按共同上级找到三条，直接父编号查不到这三条。镜像与输出离线。核对无筛选结果和旧版逐字节一致。
- [XFS V4](../../test/xfs_v4_catalog.py)三个布局各有四个已删除名称。内部日志不可读。同一份镜像只采集删除线索时，四条均归为有缺名。另行授权现存名称后均可接到根且不再缺名。小块布局保留四条未知类型记录，没有擅自归为普通文件。
- [边界测试](../../pkg/dre/directory_scope_test.go)覆盖冲突、环、缺页、局部子树、131 级的父链、隐藏在筛选范围外的损坏及 10 万次随机父关系对照。另测 11 个错误命令和 3 万次原名字节输入。
