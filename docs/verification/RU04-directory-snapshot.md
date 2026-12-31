# RU04i　把离线目录分页固定在同一份检查点上

在 [目录线索](RU03-directory-hints.md)中选中了一个名字，想继续查另外几页，或记住这次返回的 `entry_refs`。如果期间有人续跑了作业，原来的编号就不应直接用于新的检查点。先把第一页的 `job_id`、`snapshot`、筛选条件和需要的引用号一起保存。

```sh
dre query --work "$WORK" --job "$ID" --directory-tree --with-snapshot --limit 64
dre query --work "$WORK" --job "$ID" --directory-tree --snapshot "$SNAP" --offset "$NEXT" --limit 64
dre query --work "$WORK" --job "$ID" --directory-tree --snapshot "$SNAP" --hint-name member.dat --summary
```

把第一页输出的 `snapshot` 和 `next` 分别用于第二条的 `SNAP` 和 `NEXT`。没有 `next` 就已读完。修改筛选条件可以复用同一标识，但要从头分页。标识过期时重新获取第一页并重新选择，禁止忽略错误后继续使用原来的编号。查询命令只接受一个非空的 `--snapshot`，这个约束也适用于 JSONL、交付回执与分配摘要。

从结果的 `entry_refs` 中选一个编号，可[逐级检查名称来源和中断位置](RU04-directory-entry.md)。

## 能检查什么

- 仅用于可信工作目录里的已完成目录诊断。支持 ext4 普通目录、历史记录及 XFS V4 两种显式目录方式。完成的作业允许报告为 `partial`，包括未匹配的卷。返回零行不能推出源卷没有对应文件。
- 每次读取同一份原子检查点，核对工作目录、计划编号、作业阶段、驱动和请求的关系、计数、分区范围、已记录的成员校验、目录报告摘要。重用相应的目录页和条目校验器，然后在完整目录树上查找。摘要覆盖整份检查点，续跑即使只增加读取字节数也可能使旧标识失效。
- 保持原有 `--directory-tree` 不带标识时的输出。Go 入口为 `dre.QueryDirectorySnapshot(ctx, work, id, pin, q)` 和同名的 Engine 方法。第一次传空的 pin。需要自定义驱动时使用已经注册该驱动的引擎。树查询只解释 row、slack 与 journal 三种证据。
- 不需要原卷和输出目录，不执行恢复、写文件或重新检查介质。摘要用于发现状态变化，不能为可被任意改写的工作目录提供真实性证明。旧作业保留当时驱动的版本，当前驱动认识相应方法也不能证明旧判断一定正确。缺名、冲突、弱线索不会因此变成已证实路径。

## 验收

在专用 Linux 测试机把合成镜像及空输出移开。用前版写入检查点，对照默认响应字节，再逐页核对带标识响应除摘要外的内容。

| 场景 | 判据 |
| --- | --- |
| ext4，块大小为 1、2、4 KiB | 三份各 14 行。含历史的另一份共 714 行，按每页 64 行读 12 页，组合名称和父目录片段命中一行 |
| XFS V4 同一稀疏目录 | 原方法 171 行。启用弱线索后含现存名 388 行，排除现存名 344 行，两者各 217 行标记 untracked |
| GPT 分区、双成员条带 | 三次续跑均拒绝旧标识。两次模拟中断，覆盖刚创建和已完成检查点。包含指定成员 SHA-256 的运行 |
| 不适用和损坏 | 拒绝两种其他用途的作业、18 组错误参数及 22 组不一致状态。两个未匹配卷返回零行。损坏测试在重算外层摘要后进行，检查结构时同时重算目录报告摘要 |

```sh
CGO_ENABLED=0 go test -p 1 -count=1 -v -run '^TestDirectorySnapshot' ./pkg/dre
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
DRE_RESTART_TEST="$LAB/restart" python3 -u test/directory_snapshot.py "$LAB/dre"
DRE_RESTART_TEST="$LAB/restart" python3 -u test/allocation_brief.py "$LAB/dre"
```

第一条 Python 命令末尾可以附前一版本的二进制路径。第二条复测共享的分区与成员校验逻辑。以上数字来自合成样本，不能外推目录恢复比例。
