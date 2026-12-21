# 先列候选，再按对象或版本恢复

通常可以用一份普通计划完成恢复。若要先看有哪些候选，`--list-only` 只生成文件系统元数据清单。它不需要输出目录，不验证每个文件的正文，也没有交付权限。实际交付用包含选择条件的恢复计划。已知目标时直接在恢复计划指定对象即可。

## 命令示例

```sh
dre plan --source "$IMAGE" --work "$WORK" --driver xfs --list-only > listing.json
dre run --plan listing.json --approve "$LIST_ID"
dre query --work "$WORK" --job "$LIST_ID" --tree
dre query --work "$WORK" --job "$LIST_ID" --tree --unplaced

dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" --driver xfs \
  --candidate "$CANDIDATE" > selected.json
dre run --plan selected.json --approve "$RECOVERY_ID"
```

`LIST_ID` 和 `RECOVERY_ID` 分别取自已审阅的对应计划。对有活文件的样本，两份计划都需 `--include-live`。查看[按目录分页](TREE.md)中的 `targets[].candidate_id`、`key.object`、树号、快照、代次和流。若路径不明，查看 `--unplaced`。只列候选需要显式文件系统驱动。列出多个文件系统时不能同时选对象号。雕刻、卷探测和分配查询有独立的处理流程。一般的恢复计划仍然支持与雕刻合用。

| 目的 | 选择 | 约束 |
| --- | --- | --- |
| 只列删除记录和历史线索 | `--driver xfs --list-only` | 对象仅标 `listed`。没有逐文件的正文可读量或验证回执 |
| 列有确定祖先的活文件 | `--driver ext4 --include-live --list-only --directory project` | 目录条件限定对象。对象本身可能保留其他硬链接和旧名 |
| 交付同一代对象的所有流 | `--driver ntfs --include-live --object 64` | 若出现多个身份，先用候选 ID 区分。这里的 64 是示例 |
| 明确指定多个流或版本 | `--candidate "$A" --candidate "$B"` | 必须同一文件系统驱动。每个 ID 对应唯一的文件系统候选 |
| 只选目录内的确定版本 | `--object 257 --directory home` | 有效的目录链接先缩小歧义集合，交付时再作目录复核 |

## 为什么不能只靠 inode 号

真实 Btrfs 造样中，顶层的 `raw`、子卷里的 `home/report` 和只读快照里的 `before/report` 的对象号都是 257，代次也相同。三份正文分别为 16384、292011、292011 字节，后两份局部内容不同。仅对象号无法区分前两份文件的身份。`--object 257` 会列出三份，`summary.ambiguous_objects` 包含该号码，三份都不交付。限定 `home` 只交付一份。指定两个 `report` 的候选 ID 后，交付两份，各自按原件核对。

引擎按照存储版本、卷、树、快照、对象号、代次和状态判定对象歧义。同一身份的 NTFS 流可以一起选，若只要其中一条则使用 `--candidate`。`--object` 与 `--candidate` 可各自重复，不能混用。每次最多 4096 个唯一值，累计不超过 256 KiB。重复项和格式错误拒绝计划，顺序不同但集合相同的选择产生相同计划。未命中的选择出现在 `summary.unmatched`，其他已确认目标仍可交付。拓展范围、改成活文件或增加分片权限都会改变计划 ID。

## 读取与恢复

| 指定端的样本 | 镜像字节 | 清单首次运行读取字节 | 专项核对 |
| --- | ---: | ---: | --- |
| NTFS 单卷 | 50331648 | 61968 | 同记录主流与 notes 流。单独选择只交付 65 字节，两条一起选各自匹配 |
| XFS 删除 | 402653184 | 67172352 | 4 份候选。单独恢复 3 字节文件，限定未证实的旧目录则不交付 |
| Btrfs 双成员 RAID1 | 402653184 | 1826816 | 顶层、子卷、快照三重同号，按身份或目录选择。两块盘分别校验 |

- 快速清单不做整卷指纹。显式加 `--save-index` 会改为带完整来源核对的[可复用索引](INDEX.md)。`read_bytes` 计入探测、重组、日志、目录和驱动该次实际读取。内联数据、压缩、校验和回退可能导致驱动读取正文。上表是小样本测量，不能保证大盘同样比例。不可将未检查部分当成可读，也不能按 `readable=0` 认定已丢失。
- `--list-only` 重放从头枚举。完成前不持久化未完成的目录索引，完成后重放须与上次提交的候选与进度一致。来源身份或元数据不一致时停止，保留原候选。它不证明所有数据字节没有变化。
- 选取时先按驱动顺序枚举，完成重叠残片去重再筛选，避免跳过父记录后重复交付文件尾部。`filesystems[].objects` 计入已枚举对象，`filtered` 是选择剔除数。工作量仍受全体候选预算和 16 MiB 断点上限约束。实际交付仍有整卷指纹、单文件验证、输出上限、无覆盖发布与回执。中断发生在选择阶段时重新枚举，进入发布阶段后按已提交回执继续。
- 清单、目标选择和输出前复核都不能赋予额外的权限。输入来自已授权且可重复读取的普通文件视图。清单及目录线索可能包含敏感元数据，应与作业记录一起保护。

[命令行场景](../test/selectfiles.py) 与 [计划、中断、状态变化及选择反例](../internal/engine/selection_test.go) 在指定隔离远端复测。[代码 4e63034](https://github.com/zorrozou/dre/commit/4e63034) 的 Linux amd64 CLI SHA-256 为 `1cfb90469a774faaaa8f6fa17cd3abe87c67784d75b787eb188dc50011f94e6b`。
