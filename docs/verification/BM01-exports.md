# BM01b　怎样交接一批可以独立核对的恢复结果

要复核的是每件交付的实际字节和它所对应的原件。只有预览或目录截图时，可以记录这次操作，不能按完整文件计入。这里限定在 [BM01a 的五项小型子场景](BM01-holdout.md)。只演练了 DRE，原留样没有被使用。

## 分工和顺序

1. 制样方重新生成一组演练用的 `inputs` 和配套答案，分别固定摘要。操作方只收输入及清单摘要。原始制样程序和已存档留样不变。
2. 每个程序、版本、硬件环境和扫描方式分别操作。保留原始导出目录和观察记录。另在新目录按下面约定放入结果副本。只能使用许可允许的能力。未核实许可不得作为实际扫描记录。
3. 操作方单独保存封存摘要并交接整个目录。核对方须从相同输入、实物和原始记录重算，不能用随附的新摘要替换先前的记录。核对答案前需要复查操作日志与声明是否相符。摘要只能发现与先前封存的差异，不能独立证明版本、授权或操作经过。
4. 仅限指定的隔离测试机、无人并发修改的私有实验目录和人工合成样本。保留原始记录时注意其中可能包含实验路径。不要将实物、日志、许可资料或测试机标识上传到公开仓库。

## 目录和字段

使用 [blind_exchange.py](../../test/blind_exchange.py) 复核。目录平铺，全部文件为只读、单链接的普通文件。控制文件 `run.json` 为 UTF-8，至多 1 MiB。每项有一份非空的 `B01.log` 至 `B05.log` 操作记录，各至多 4 MiB，保留原始导出与编号之间的对应关系。实物依次命名为 `B01-0001.bin`、`B01-0002.bin` 等。每项最多 128 件，全部实物合计最多 64 MiB。不得附加未列入的文件。

| 层级 | 需要的字段 |
| --- | --- |
| 整批 | `schema` 固定为 `recovery-exports/1`，`manifest` 为输入清单 SHA-256。`product`、`version`、`binary`、`permission`、`rig` 分别记录程序、版本、程序 SHA-256、操作许可和实验环境代号。许可取 `export`、`preview` 或 `unverified`。 |
| `cases` | 依次包含 B01 到 B05。每个 `case` 的 `state` 取 `exported`、`empty`、`preview`、`blocked`、`failed` 或 `not-run`。有实物才填 `exported`。被阻止、未执行和尝试后没有结果分开保留。 |
| 操作 | `scan` 取 `default`、`deep`、`custom` 或 `none`。`assembly` 在 B05 取 `automatic` 或 `manual`，其他场景或未操作时取 `none`。`parameters` 记录参数摘要。`interventions` 和 `elapsed_ms` 记录人工干预次数和经过毫秒。 |
| 定位 | `identification` 未知时填 null。B02 可提供 `offset`、`length` 和 `volume`。B05 可提供 `array`、`slots` 和 `missing`。标识用 32 个小写十六进制字符，盘位按本次输入文件先后给出，从 0 开始计。 |
| 实物 | `rows` 依编号排列。每项 `quality` 取 `whole`、`fragment` 或 `unknown`，`status` 取 `deleted`、`live` 或 `unknown`。`original` 给出原相对路径或 null，`relation` 取 `confirmed`、`hint` 或 `unknown`。仅 B03、B05 可填 `offset`，为逻辑卷内字节位置，未知填 null。原路径只作为声明保留，不能用于打开文件。 |

[逐件评分](BM02-scores.md)另列收件后的判断依据、部分结果和重复件。

## 重新演练

使用一次性实验目录。先按 BM01a 的制样说明取得目录及清单摘要。DRE 适配器从同一批实际回执和原始报告生成实物副本及操作记录。耗时包含定位、计划、执行、查询和读取交付，不包含制样、续跑、封存和评分。未发布版本以本次构建摘要标识。

```sh
python3 test/blind_dre.py run "$bin" "$inputs" "$manifest" "$lab/trial" "$lab/exports" "$rig"
python3 test/blind_exchange.py "$inputs" "$manifest" "$lab/exports"
```

两处实物摘要必须相同。也可执行 `python3 test/blind_dre.py "$bin"` 完成一次临时演练。五项共 14 件，原有逐件判定通过。额外拒收 30 组字段矛盾、重复键、未声明文件、链接及大小越界等交接。分别改变一份正文、一份记录和清单原始字节，三次重新封存摘要均不同，恢复原样后再次相同。该步骤尚未根据答案判定其他工具的结果。
