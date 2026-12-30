# GA01c　保留原作业并用已核对的旧程序恢复六种中断

回退的目标是取回原来那份程序和对应的作业。新版计划、确认编号、输出目录都要独立保留。这里做的是 Linux 实验机上的进程切换，不改系统安装或生产流量。

另见[重复清空后的回退](GA01-checkpoints.md)，包括独立取回旧工作区和合成输入留存。

## 怎么复验

使用 [XF03k](XF03-shared-retirement.md) 的强制分步删除样本，旧版为 [xfs/38 的已验证开发树](https://github.com/zorrozou/dre/commit/7d842aebed6ef9a3e0120018220d0078fbd9fc49)。在指定实验环境核实源码树、Go 工具链和固定的 CLI 及退出测试程序摘要。两份程序均从相同的可信源码单独构建。保留前次确认的独立摘要，不要将未经核对的外来程序作为参考。

```sh
CGO_ENABLED=0 go build -buildvcs=false -trimpath -o "$previous" ./cmd/dre
CGO_ENABLED=0 go test -buildvcs=false -trimpath -c -o "$worker" ./pkg/dre
```

进入本次源码，准备本次构建 `$current`、[实验批次](GA01-build.md)及其清单摘要。执行[回退演练](../../test/offline_switch.py)。

```sh
export DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1
python3 test/offline_switch.py "$current" "$previous" "$previous_pin" "$worker" "$worker_pin" \
  --batch "$batch" --pin "$pin"
```

去掉最后两个选项可按直接构建演练。带选项时按 [GA01b](GA01-bundles.md) 生成并核对本批 Linux amd64 包，取出的字节还要与已经构建的程序一致。完整文件系统回归设置 `DRE_ROLLBACK_PRIOR`、`DRE_ROLLBACK_PIN`、`DRE_ROLLBACK_WORKER`、`DRE_ROLLBACK_WORKER_PIN` 后会自动执行直接构建的演练。

## 每轮核对什么

- 同一只读镜像上创建六份 xfs/38 列表及索引。按索引交付时，在创建、加载索引、写入、文件发布、记入回执和完成六处强制退出。
- 新版分别尝试接手这 6 份作业和 6 份索引来源计划。旧版另尝试接手新版作业。合计 13 次拒绝，原作业文件内容、文件号、链接数和权限不变。
- 新版另建作业并单独确认，导出 3 个对象、4 个回执，共 530,405 字节。旧目录不变。前版程序更改一个字节时拒绝恢复。取一份已复核的独立前版程序，在原作业目录完成六次中断，每次再续跑一次。每份只交付原来的克隆 131,072 字节，旧索引仍可查询，新目录和交付文件不变。
- 最后重新打开新版作业，复核来源会多读整份镜像 402,653,184 字节。单独核算这次读取。除累计读量外，重新打开的报告须与第一次相同，回执及交付实物逐项一致，旧作业也保持不变。
- 直接构建和来自本机构建批次的实验包两轮均通过。这个实验只覆盖上述 DRE 版本和合成文件系统，不能外推到生产回滚、其他平台、版本间自动迁移或旧工具的作业目录。
