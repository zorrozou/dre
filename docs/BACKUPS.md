# ET06b.2　重格式化后怎么找出旧卷

原卷的起点和授权范围已知，主位置现在可能属于另一个文件系统。`--probe-backups` 先盘点驱动能核验的卷头。例如下面的实验把一个 ext4 卷改造成块长不同的 ext4。一次探测同时给出两组 UUID，各自的块长、主位置和 11 个备份位置。主位置只属于新卷。

## 命令与报告

```sh
dre plan --source "$IMAGE" --driver ext4 --probe-backups --work "$WORK" > "$PLAN"
dre run --plan "$PLAN" --approve "$PLAN_ID"
dre query --work "$WORK" --job "$PLAN_ID"
```

- 整盘中的已知卷用 `--partition`，或 `--read 起点:长度`。偏移均从授权卷的零点计算。支持已重组的单个逻辑视图，不支持多个独立的文件系统成员。没有输出目录，没有文件清单和正文。不能在同一计划中混用恢复、找卷、索引、块长比较或分配查询。
- `summary.backup_survey` 给出扫描完整性、布局数、**不计主位置**的备份数、相互印证的布局数和冲突布局数。`complete` 只表明授权范围内本方法的扫描走完且没有已知缺口。发生冲突时仍可完成盘点，作业状态为 `partial`。缺口或无可用分区时完整性为假。超出读量、记录上限或执行中断时不发布临时布局。
- `backup_layouts` 逐项给出 `volume_id`、`layout_sha256`、卷长、块长、驱动字段、`primary` 和 `copies`。卷头记录保存位置、长度、槽号及单页 SHA-256。ext4 的卷身份为不含连字符的 UUID 小写十六进制，槽号为块组编号。`fields` 记录块数、块组和 inode 几何、日志 inode 号及特性位。摘要用于复核同一组证据，无法确定数据的最后写入者。
- 报告以首次观测偏移排序。在一份镜像里见到多个 UUID 很正常。不得仅按位置、数量、时间或卷长选择目标。先核实历史身份，再判断旧日志状态和新卷占用。

| 布局状态 | 含义 |
| --- | --- |
| `primary_only` | 仅发现主位置 |
| `single` | 1 份备份。即使主位置仍在也未达到两份 |
| `corroborated` | 同一身份有至少两处不同槽号的备份，稳定布局一致 |
| `conflict` | 同一卷身份出现多种有效布局。每种布局单列，禁止多数裁定 |

### 适用范围

[ext4 驱动](../internal/fs/ext4/backup_probe.go) 依 [ext4 卷头](https://docs.kernel.org/filesystems/ext4/super.html)和[块组](https://docs.kernel.org/filesystems/ext4/blockgroup.html)检查已支持几何、`metadata_csum`、校验类型、卷身份、组号和实际位置。只处理卷长不超出授权范围且与视图同起点的卷，最多 65536 个组。扫描以 1024 字节对齐，标记命中上限 1048576。日志中的历史页或被移动的备份无法用错误地址充当第二份副本。

目前只列能按已支持格式核验的卷头。未设置元数据校验、需回放、特性不受支持、校验失效、范围不足等都会漏报。需要核对旧日志与内联正文时，另选[指定旧卷的恢复方法](verification/M3-prior-journal.md)。卷头缺失且只检查同卷时看 [backup 和 backup-gdt](verification/M3-ext-backup.md)。没有足够的卷头时可单独评估[历史页尺寸](BLOCK_PROBE.md)。

## 供其他驱动复用

[`BackupProber` 与 `SurveyBackups`](../pkg/fsdriver/backups.go) 的[独立示例](../examples/backups/backups_test.go)使用带校验的自定义 512 字节页。通过 `dre.Request.ProbeBackups` 单独授权，`dre capabilities --details` 的 `probe_backups` 标明可选驱动。版本标记 `+backup-survey/1` 只用于这类作业。

1. 驱动只根据授权视图核实签名、页校验、身份、格式规定的地址与几何，按偏移递增同步提交 `BackupHeader`。`Slot=0` 专指主记录。稳定字段应编码卷身份，排除独立变化的计数与副本序号。回调结束后可以复用输入缓存。
2. 公共层在同一个视图逐页复读并对比，核对边界和顺序。拒绝重叠、同布局重复槽号、第二个主记录、观察值和页面不符、同一稳定键对应不同参数。共享存储上的两个逻辑位置不能证明底层设备物理独立。
3. 每次探测按 `--max-candidates` 限制卷头数，默认 4096，含主位置。硬上限 65536 处、1024 种布局、每页和稳定编码各 1 MiB、复读与编码各累计 128 MiB、留存稳定编码 16 MiB。每种布局最多 32 个无符号字段。任一回调失败整次终止。驱动也应立即返回错误。
4. [执行层](../internal/engine/backups.go)只在最终检查点保存清单。重启会重新核验输入、布局和证据。不能把报告当成读取新范围或导出文件的授权。

## 远端验证

[test/backups.py](../test/backups.py) 使用 5 张由 Linux 重新格式化并写入数据的 384 MiB 镜像。原卷均为 4 KiB ext4，随后在新卷写入、删除并保留控制文件。逐位置核对原 UUID 与实际 CRC，另与旧命令的 UUID、块长、特性位、几何、证据数量、组号、块号和字节偏移比较。

| 新格式 | 幸存的原组号 | 其他 ext4 备份 | 与原探测结果 |
| --- | --- | ---: | --- |
| 1 KiB ext4 | 3、5、7、9 | 7 | 新旧两套身份和位置均一致 |
| XFS | 5 | 0 | 均判为单份，证据不足 |
| NTFS | 1、3、5、9 | 0 | 一致 |
| FAT32 | 3、5、7、9 | 0 | 一致 |
| exFAT | 3、5、7、9 | 0 | 一致 |

共 17 处旧卷和 7 处新卷备份。这里的幸存数量依赖格式化参数与之后的写入，不能当作其他卷的概率。另用一张 48 MiB ext4 检查 5 处备份和主位置、UUID 分裂、同身份不同稳定字段、错位、校验损坏、单字节缺口、513 字节错位、截短、GPT 选区、错误授权和读取上限。四成员条带分别在创建、盘点后提交前、完成后三处退出，各重启两次。[通用反例](../pkg/fsdriver/backups_test.go)含吞掉回调错误、越界、伪造页、取消和 30 万次变异。

在获准的隔离远端设置 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1` 运行 `scripts/verify-filesystems.sh`。单独测试时还需设置 `DRE_RESTART_TEST`。可选旧工具对照沿用 [ET06a 的只读适配器](verification/M3-ext-backup.md)。DRE 运行不需要这些对照工具。

## XFS 分配组

使用 `--driver xfs --probe-backups`。XFS v5 的卷头没有可直接读取的分配组号。驱动核对每个头的块长、扇区、原始位置与相邻的 AGF、AGI。二者都须给出正确组号、长度、元数据 UUID 和 CRC。单独复制到日志或普通文件的卷头不算新副本。主位置不计入备份数。原始卷头与次级卷头的根编号、计数和初始化状态可能不同，盘点不确认根目录或文件。恢复前还要核实时间点和卷归属。

[三种布局与整组损坏复验](verification/M3-xfs-backup.md)覆盖十个次级位置。主扇区坏而第 0 组仍可用时用 `backup`。第 0 组头部清零或缺失、其余组可相互印证时用 `surviving-groups`。二者均需单独制定恢复计划。两种方法均要求足长。[卷尾缺失](verification/M3-xfs-truncated.md)时另用 `--method truncated`。
