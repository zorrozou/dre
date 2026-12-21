# ET05a / FS03e.1 · 外部 JBD2 的身份与正文

[ext4/9 实现 b4b2c41](https://github.com/zorrozou/dre/commit/b4b2c41)　[绑定逻辑](../../internal/fs/ext4/external.go)　[日志扫描](../../internal/fs/ext4/jbd2/log.go)　[内核样本](../../test/create-extlog.sh)　[集成测试](../../test/extjournal.py)

## 使用

提供同一时间点的两份离线镜像。主卷称为 `data`。一个附件的角色必须是 `ext4-journal`，成员 ID 可自选。读取不使用盘面上遗留的设备号，运行时不挂载、不回放、不修改两个源。

```json
{
  "members": [
    {"id":"fs","path":"data.img"},
    {"id":"log","role":"ext4-journal","path":"journal.img"}
  ],
  "views":[],
  "target":"fs",
  "attachments":[{"id":"wal","role":"ext4-journal","view":"log"}]
}
```

将上图存为 `pair.json`。使用已有的独立工作和输出目录，创建单独的日志历史计划。

```sh
dre plan --storage pair.json --work work --output out --driver ext4 --method journal > plan.json
```

检查计划及两个来源，用实际计划 ID 执行 `dre run --plan plan.json --approve PLAN_ID`。默认多方法也可能从当前仍保留的 inode 提取正文。验证历史路径时要显式选 `journal`，按 `file.key.snapshot`、证据和物理位置判断。只查空间状态可改用 `--inspect-allocation OFFSET:LENGTH --allocation-history`，查询对象为主卷。

## 为什么分开处理两个地址空间

| 阶段 | 检查和传递的依据 |
| --- | --- |
| 计划 | `ValidateMembers` 只接收角色、大小、缺失标记。拒绝两个日志、错误角色和把外置日志带进雕刻。`usage.MemberScope` 阻止把日志当作有主卷分配位图的设备 |
| 主卷 | 校验元数据、日志标记、为零的内部日志 inode 和已声明的外部 UUID。只使用授权的视图 |
| 日志容器 | 检查签名、设备类型、支持的特性、块大小、容量、声明的 CRC32C 和与主卷相符的日志 UUID |
| JBD2 | 1 KiB 采用块 2，2 和 4 KiB 采用块 1。校验格式、日志 UUID、唯一登记者的主卷 UUID、首块和总长。只解释干净、受支持的日志。记录块号和环回卷按整个附件的起点计算 |
| 恢复 | 在环上核对提交连续性、描述符、日志数据、撤销和删除记录。普通 extent 位置指向主卷。若历史正文在 inode 和 `system.data` 内，两段都指向日志附件。来源追踪再经过切片或阵列还原到底层输入 |
| 交付和重启 | 附属输入与主目标分别计入作业身份。主卷指定缺口不会抹掉日志区间。若日志不匹配则没有依据从它恢复，独立可读的当前文件仍按获准的方法处理。接口返回部分状态，旧工具的退出码及全局拒绝规则尚未做兼容封装 |

磁盘语义参考 [ext4 外部日志](https://docs.kernel.org/filesystems/ext4/journal.html)、[ext4 超级块](https://docs.kernel.org/filesystems/ext4/super.html)、[JBD2 用户列表](https://github.com/torvalds/linux/blob/master/include/linux/jbd2.h) 和 [e2fsprogs 上的创建规则](https://github.com/tytso/e2fsprogs/blob/master/lib/ext2fs/mkjournal.c)。

## 2026-12-21 指定远端结果

用内核私有挂载命名空间从零生成 64 MiB 数据卷与 16 MiB 日志卷。创建工具要求日志以块设备呈现，所以仅给新建的临时普通文件分配 loop，按 backing file 验明归属，正常卸载后释放。造样脚本只接受三种块大小，安装包与设备权限均不属于 DRE 运行依赖。

| 项目 | 实测 |
| --- | --- |
| 三种块大小 | 每份删除 15099 字节普通文件、93 字节体内文件和 32774 字节稀疏文件。每组 3 件、47966 字节。内联字段位于日志的两个物理位置，分别按 60 与 33 字节核对。没有把存活的 4111 字节文件计入 |
| [独立旧工具同镜像对照](../../test/extlogbaseline.py) | 两边都明确使用日志方法。每组读取同一对只读文件，独立检查实际导出内容。三组旧程序均正常退出，各 3 件与原件一致，DRE 各 3 件一致，未遗漏。这里计算的是 3 份原件在 3 种布局下的 9 次匹配 |
| 旧组复验 | [9 组 62 次](M3-history.md)的 21 个已知目标中，原工具各模式正确集合为 17 个，DRE 默认结果为 21 个，未漏旧正确件。与上行分开统计 |
| 14 类异常日志 | 不提供、声明缺失、另一对镜像、只改主卷所指日志 UUID、截短、容器或 JBD2 CRC 损坏、日志 UUID 不符、登记者不符、多个用户、待回放、错首块、提交校验失败和读取缺口。单选日志方法时均无错误交付，仍可独立核对当前文件 |
| 主卷读取缺少 73 字节 | 在普通文件偏移 33 处准确保留缺口，三件共交付 47893 字节，日志里的体内文件完整 |
| 存储组合 | 日志前加 27 字节前缀后通过独立切片绑定。主卷另一次置于 MD RAID1 两个具有互补缺段的成员上。各组仍得到相同三件。此阶段还没在同一 PV 的不同 LV 上完成该步骤 |
| 占用和回卷 | 同一 4096 字节主卷范围现为空闲。正确日志另证曾释放，错误日志返回历史未知。构造的 1 KiB 日志从块 9 回到块 3，按整个设备定位数据、撤销与提交，伪造地址和用户无匹配 |

Linux amd64 两轮纯 Go 构建 SHA-256 为 `548811eeab887d846e303fc6263acc10e22e5b7840a2f13b4cd0cfbac8e522ec`。只在指定的隔离测试服务器复现。

```sh
export DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 PYTHONDONTWRITEBYTECODE=1
CGO_ENABLED=0 go build -trimpath -o dre ./cmd/dre
go test ./internal/fs/ext4/... ./pkg/usage
python3 test/extjournal.py ./dre
```

同镜像对照另需独立取得的旧程序、版本记录和隔离运行器，参数名见脚本。运行器通过固定的 `log` 同级文件传入外部日志。旧程序、运行日志、私有样本和身份均不随项目发布。

## 未完成

主卷和日志 UUID 不能证明两份同源克隆来自同一时刻。仍需保证时间点一致，独立检查跨时期替换、不同 LV 的同源映射和续跑。此批小目录在 inode 内，历史目录项还未取回，正文按内容核验且不授予推测路径。未覆盖快速提交、需要回放的脏卷、多用户日志、全部旧格式、生产介质与跨操作系统运行。原工具的行为全集与商业软件对照仍待完成。
