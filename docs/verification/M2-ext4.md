# ET01、ET02、QA03 · ext4 单驱动实验

后续增量见[组描述符 CRC16 和 ext3](ET-gdt.md)、[打开后删除](M3-orphan.md)与[历史索引页](M3-history.md)。本页只记录早期实验。

2026-12-21。测试代码 [9a7c702](https://github.com/zorrozou/dre/commit/9a7c702) 的树为 `d5126db4d2d15f92099f327aa7d437c8790e0429`。远端 Linux amd64，内核 7.0.0-43-generic，e2fsprogs 1.47.2，Go 1.26.8。纯 Go 可执行文件摘要 `f0fa883aed6372ed38c83a18c4baa495ac96489907363fddbb2f9600cb501dba`。独立 [ext4 判分脚本](../../test/ext4.py) 通过 CLI 只选择 `--driver ext4`，关闭所有雕刻。

## 复现

在指定远端、普通用户、可信源码根目录执行。第一行复核基础回归。第二行只对新建普通文件造样。第三行另加真实内核删除操作。第三行会调用 sudo 进入私有挂载命名空间，以新建的临时普通文件作为 loop 后端。脚本不接收设备路径。只在隔离实验环境使用并先查看 [造样脚本](../../test/create-kernel-image.sh)。DRE 本身始终以普通用户读取卸载后的只读镜像。

```sh
DRE_REMOTE_LAB=1 scripts/verify.sh --fixture "$FIXTURE_DIR/_1.cfs"
DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh
DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 scripts/verify-filesystems.sh
```

介质的创建时间和事务号可能变化。判分器在造样前独立确定文件内容，重放后逐字节检查每一份交付并排除额外输出。测试结束核对过临时挂载点和 loop 关联，均已释放。

## 观察

| 样本 | 实际结果 |
| --- | --- |
| 4 KiB、1 KiB ext4，4 KiB 内联 ext4，1 KiB 传统指针 ext2 | 四组现存对象、两份删除对象、限定目录、331 字节偏移切片均通过。覆盖双重间接块、多段 extent 树、66 字节内联、稀疏、未写入、硬链接和空文件 |
| 人为缺 1,024 字节 | 只交付两侧可读部分和另一完整文件。缺段没有补零 |
| 把原文件第二个块重新标为已分配 | 中间块未导出，两个安全区间和另一个对象符合预期 |
| 超级块校验损坏 | 返回不支持或不完整状态，无交付 |
| Linux 正常创建、改名、增加硬链接、逐次同步和 unlink | 三个删除 inode 当前长度都为 0。以已提交 JBD2 历史匹配后分别找回 131,083 字节、0 字节和 3 字节，实际交付全部与预期一致。仍存在的文件没有被算作误删 |
| 限定 project 目录 | 能找到历史名称，完整历史祖先链未证明。三份暂缓，零实物 |
| 分别破坏日志超级块、事务提交校验 | 不能确认已删除文件原始长度，未制造错误空文件 |
| 只更改大文件的 inode 代次 | 被更改的一项未交付，其他两项仍匹配 |

[日志单元测试](../../internal/fs/ext4/jbd2/log_test.go) 另验环回、序列回绕、撤销记录、数据和描述符校验、缺失、身份与取消。原 94 个 CLI 输入、全库单元、竞态、vet 和五目标构建通过。跨平台仍只有 Linux amd64 实机。扩展接口没有要求 ext4 驱动自行操作镜像文件、工作区或输出路径。

## 边界与后续

- 支持有完整卷几何的普通镜像，检查 [超级块与块组](https://docs.kernel.org/filesystems/ext4/super.html)、[inode 数据映射](https://docs.kernel.org/filesystems/ext4/ifork.html)、[内联](https://docs.kernel.org/filesystems/ext4/inlinedata.html) 和 [元数据校验](https://docs.kernel.org/filesystems/ext4/checksums.html)。传统 ext2 样本通过只代表此次组合。
- [JBD2](https://docs.kernel.org/filesystems/ext4/journal.html) 限于干净内部日志、v3 校验、能找到相同代次的删除记录和保留的活跃版本。读取历史，不回写日志。外置日志、待回放卷、快速提交、复杂历史树、完整撤销组合、加密、bigalloc、meta_bg 和受损超级块重建仍待实现或验证。
- 当前块为空闲只能排除一部分冲突，无法证明此前没被覆盖。`mapped` 表示范围可读，交付复读一致也不能保证历史内容正确。已删除 inode 长度为零且找不到可信历史时会保留未决记录。
- 后续以独立盲样和历史工具正确结果并集核对。不得把这批受控数据的通过比例外推为真实场景恢复率。
