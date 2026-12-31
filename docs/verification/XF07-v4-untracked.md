# XF07z.4　查看没有当前文件记录的旧名线索

**有些文件名仍在目录页内，对应的文件编号却已从当前索引消失。** 默认目录诊断继续要求能核实索引中的编号。需要单独调查这类名称时，可选择 `v4-released-names`。对照当前分配后，明确标为 `untracked`。这批证据适合找同一批文件、核对历史清单，不能证明过去有过对应的文件，也不能用作交付路径。

## 适用范围和操作

适用于范围完整的旧 XFS V4 卷。即使内部日志无法读取，也可以独立核对目录。和 `v4-owners` 一样，需要可复核的全卷分配及归属。仅检查能验证名称索引和数据页的现存目录，额外线索只来自 `leaf-data` 页内的旧记录。

```sh
dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" \
  --driver xfs --method v4-released-names --inspect-directories > "$PLAN"
dre run --plan "$PLAN" --approve "$ID"
dre query --work "$WORK" --job "$ID" --directory-tree --summary
dre query --work "$WORK" --job "$ID" --directory-tree --hint-state untracked --limit 32
dre query --work "$WORK" --job "$ID" --directory-tree --hint-state deleted --limit 32
```

计划文件另存于工作区和输出目录之外。用审阅过的计划编号替换 `ID`。若已经获准查看现存目录名，可在规划时加 `--include-live`。保留原始名字节、父编号和引用位置，用已知目录清单复核。旧 XFS 计划和索引升级到 `xfs/72` 后需要重建。

| 目录观察 | 能核实到哪一步 |
| --- | --- |
| `deleted` | 本方法中，旧名残留、唯一的失效索引与当前文件记录索引中仍存在的空闲槽一致。 |
| `untracked` | 仍可核对旧名和失效索引，但看不到对应的编号记录。推算地址所在的整个块当前空闲。历史身份无法确认。 |
| 未显示 | 包括有效索引冲突、重复哈希、编号复用、系统保留、无分配依据、目录不完整等。查无记录不能证明从未有过该文件。 |

`untracked_names` 是当前筛选范围的弱线索行数，已包含在类型统计和总行数内。为零时省略。查询时可叠加[父链和编号条件](RU04-diagnostic-subtree.md)。`slot.untracked_record` 是由目录中的编号计算出的假设地址，不包含该处的文件记录或正文。禁止据此推断文件区段、选择文件版本或覆盖业务目录。

## 实验结果

[Linux 受控样本](../../test/xfs_v4_untracked.py)复用[整页回收对照](XF07-v4-sparse.md)。旧版和新版的 `v4-owners` 分别核对，除驱动版本外报告及读取量一致。新方法保留原有页面和记录，另外列出以下线索。

| 样本 | 原有删除线索，含子目录 | 另列的弱线索 | 推算涉及的块数 | 两种方法包含现存名称时各自读取 |
| --- | ---: | ---: | ---: | ---: |
| 单叶 | 6 | 0 | 0 | 176,104 B |
| 一张空闲表 | 123 | 217 | 15 | 10,477,348 B |
| 两张空闲表 | 40 | 2 | 1 | 18,112,292 B |

每份大目录样本的本层各删除 1,024 个普通文件，子目录另删 4 个。本层普通删除线索分别为 119 和 36 条。219 条额外线索通过独立造样记录逐条核对原名、编号和目录页。推算块以 `xfs_db freesp -d` 扣除分配组专用空闲列表后核对。两次系统调用跟踪分别观察 1,009、2,873 次源文件读取，均未触及这些推算块。将这些块全部设为不可读后结果仍一致。三卷文件交付均为零。

## 验收边界

- [驱动](../../internal/fs/xfs/v4_untracked.go)只在完整的归属核对后查询已验证的分配索引。校验地址范围、分配组、保留区和空闲状态。已分配的编号或受保护的区域不能当作没有记录。槽内仅余低四字节时仍要求卷内编号能够用四字节表示。
- [计划](../../internal/policy/plan.go)要求单独的方法和目录授权，禁止与常规恢复、索引、历史目录、分配检查混用。[报告](../../internal/engine/directory_untracked.go)核对位置、对齐和重复引用，不允许占用现有目录及索引证据所在块。额外记录计入候选预算。
- 错误编号、编号指向现存目录、分配树不可读、预算差一项均单独测试。四路条带偏移 513 字节，在作业创建和结束时分别中断，各续跑两次。复测后逐字节核对源卷，目录结果始终为 `partial`。

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^Test(V4Untracked|DirectoryUntracked)' ./internal/fs/xfs ./internal/engine ./pkg/dre
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
DRE_XFS_UNTRACKED_IO=1 DRE_RESTART_TEST="$LAB/restart" python3 -u test/xfs_v4_untracked.py "$LAB/dre"
go test ./internal/fs/xfs -run '^$' -fuzz '^FuzzV4Untracked$' -fuzztime=100000x -parallel 3
```

系统调用跟踪使用实验机上的 `strace`，只记录造样文件的读取区间。需要比较上一版时，另传旧程序路径作为 Python 脚本第二个参数。
