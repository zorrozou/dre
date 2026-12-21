# 固定多份日志的离线时点

各日志的序号只在本日志内有先后意义。假设槽位 A 的局部写入 94 和槽位 B 的局部写入 2 都指向同一目录项。若能证明 A 的 95 在 B 的 1 之前，便能选 B 的 2。若只有两个局部序号，两份记录都必须作为冲突线索保留。即使两份记录恰好值相同，仍不能据此证明发生顺序。

[独立示例](../examples/cut/cut_test.go)可在仓库外编译。[实现](../pkg/history/cut.go)只使用已核实的离线证据。它不访问活动集群，不申请锁，不执行回放或写回。

## 从两个独立来源开始

1. 驱动提交 `Fence`。这是能证明同一卷、同一离线时点和所有应有槽位的记录，包括每个槽位在该时点应达到的局部提交位置。只把各份日志读到的最后序号拼成一张表，无法建立这份证据。
2. 分别校验日志，提交 `Journal`。每份须与同一同步记录相符，逐项核对卷、槽位、槽位占用代次、独立时间轴、连续窗口以及实际选取的头。窗口可以更长，返回的记录不能越过已选位置。若该卷无法证明有一致的离线时点，请仅报告独立观察。不能把未知日志伪装成无修改。
3. 按格式提供 `Precedence`，表明两个槽位的特定事件有严格先后关系并给出来源。只允许已选前缀内的事件。交接依据不完整时保留不可比关系。已选前缀依赖尚未包含的事件时，须拒绝这份同步记录。
4. `history.NewCut` 检查匹配关系，构造不可变的有向图。同一时间轴只连接相邻的交接点和选定头。跨节点边只来自交接证据。重复、超限、环路、未知槽位、缺失日志和代次变化均会拒绝。没有该层本身的盘面认证时，数据结构检查不能替代它。
5. `history.ResolveCut` 用同一个完整对象键向每份日志查询选定位置以内的最后一条记录。可在回调中调用 [Index.At](../pkg/history/index.go)。没有修改也必须返回匹配的头与同一键，状态为 `Absent`。`ErrGap` 和 `Unavailable` 阻止选择。局部冲突同样阻止跨日志选择。只有一个候选确定晚于其他全部记录，且状态为 `Present`，才能取值。确定最新的是 `Revoked` 时保留撤销，多份不可比记录则返回 `Conflict` 并清空候选载荷。各日志都无此键才返回 `Absent`。
6. `Cut.Fence()`、`Journals()`、`Links()` 给出核对后的输入副本。`Resolution.Latest` 返回终止项的槽位和局部位置。先在驱动核实对象与版本，再把依据加入候选证据。不靠本地时钟或节点号打破平局。

最多 1024 份日志、65536 条跨节点关系。建图排序，查询按拓扑逆序传播，每次只遍历同步点和依赖，内存与原始序号跨度无关。

## 验收证据

指定远端以非特权用户运行。`scripts/verify-driver.sh` 包含纯 Go 示例。以下最后一条需临时目录里可执行的 `mkfs.gfs2`、`gfs2_edit`、`mkfs.ocfs2` 和 `debugfs.ocfs2`，也可在存储回归设置 `DRE_JOURNALS=1`。

```sh
go test -race ./pkg/history -run '^TestCut' -count=32
go test ./pkg/history -run '^$' -fuzz '^FuzzCut$' -parallel=8 -fuzztime=500000x
DRE_REMOTE_LAB=1 python3 test/offlinecut.py
```

- [独立图对照](../pkg/history/cut_test.go)穷举每个随机输入的全部 15 个时点，用传递闭包计算先后、冲突和环路。50 万次随机输入、32 轮竞态。另测 1024 份日志，局部编号上限为 2 的 62 次方，与小编号混合。
- [造样程序](../test/offlinecut.py)每次新建两份 512 MiB 临时普通文件，各 3 个槽位、每份日志 8 MiB。两份样本均是刚格式化、从未挂载的离线卷。这一事实是外部时点依据。创建工具限于测试，路径只来自临时目录。`gfs2_edit -p` 即使只打印也需以读写模式打开它自己的新样本，工具执行前后计算整份 SHA-256 确认未改。随后去掉写权限，Go 只读打开。
- [GFS2 盘面](https://raw.githubusercontent.com/torvalds/linux/master/include/uapi/linux/gfs2_ondisk.h)采用 gfs2-utils 3.6.1，从日志目录、清洁状态和日志打印结果取独立位置。[只读用例](../examples/cut/offline_test.go)核验 6144 页的日志 inode、物理与逻辑位置、序号、头校验和及剩余区域 CRC32C。每份日志各自在不同位置回卷。序号相同也不产生跨日志关系。
- [OCFS2 日志](https://raw.githubusercontent.com/torvalds/linux/master/fs/ocfs2/journal.c)采用 ocfs2-tools 1.8.9，核对三槽、未占用槽位表、系统目录、恢复代次、日志 inode 和 [JBD2 超级块](https://docs.kernel.org/filesystems/ext4/journal.html)的块大小、长度、UUID 和初始状态。不能仅据 `s_start` 推断已经清洁。两种卷各查成员反序、缺一份与槽位代次错误。
- 实际卷只验证新卷上可读取的日志位置和头。真实集群交接、活动事务、故障切换、多节点日志回放与文件恢复均未验证。GFS2、OCFS2 暂时归在“驱动可接”，没有登记为 CLI 文件系统。
