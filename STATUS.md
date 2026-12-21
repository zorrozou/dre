# 进度与交接

> 2026-12-21　首次小镜像恢复联调通过。实验版，尚无正式发布。当前进入 M2 单卷恢复开发。

[文件系统扩展评审](docs/FILESYSTEMS.md) 已按盘面、版本、成员、目录层和证据来源梳理通用基础方法。[驱动开发指南](docs/DRIVER_GUIDE.md) 和 [教学模块](examples/tinyfs/tinyfs.go) 已可用。[外部模块验收](docs/verification/M2-drivers.md) 覆盖仓库外编译与恢复、重放、多成员只读映射和目录层反例。

## 接手入口

- 先查 [续作指南](docs/RESUME.md)、[任务图](docs/ROADMAP.md)、[开发分支](https://github.com/zorrozou/dre/pulls) 和 [未决项](https://github.com/zorrozou/dre/issues)。
- 从某次验证过的提交恢复时，先核对新增提交及配置变化。只在授权的远端运行 `DRE_REMOTE_LAB=1 scripts/verify.sh`。原复合样本额外指定 `--fixture`，未提供时只跑公开语料。
- [M1 验证记录](docs/verification/M1.md) 对应 `88e17b6`，包含五组 CLI 用例、进程中断、构建矩阵、实物比对与未验项。[PR #2](https://github.com/zorrozou/dre/pull/2) 汇总变更。

## 当前证据

| 范围 | 已做 | 待补 |
| --- | --- | --- |
| M0 · BA01、EN01 | 已核对三套工具版本与入口。远端 Linux amd64 已具备 Go、Python、文件系统造样工具 | 逐项运行历史行为，Windows、macOS 原生环境及商业工具许可 |
| M0 · CT01、CT02、QA01 | 普通文件 API、范围、映射视图、短读与缺口、独立判分规范 | 多成员、快照、压缩单元、对象代次与盲评 |
| M1 · QA02、FC01、VL01、CA01 | 原件与独立封装样本的 A 至 E 五组联调通过，按来源保留重叠证据 | 复杂嵌套与多尾消歧，补齐历史格式规则 |
| M1 · PL01、IO01、CM01、JB01、EX01、RU01 | 单文件授权、断点、CLI、分段交付、复读、16 组进程中断通过 | 真实断电、设备故障、大规模索引与跨平台实机，不能外推为生产通过 |

- [RU02、VL02、FC02 第一批](docs/verification/M2-carving.md) 已验证双格式独立开关及共享扫描。单卷文件系统驱动、多个分片合并仍在后续范围。

- [ET01 / ET02 单驱动](docs/verification/M2-ext4.md) 已验证普通 ext 镜像、保留映射的删除和 Linux 内核删除后的 JBD2 历史取证。完整历史日志与原工具对照仍待补齐。

- [NT01 / NT02 基础流](docs/verification/M2-ntfs.md) 已通过 512 与 4096 字节扇区、Linux NTFS3 误删、命名流、别名、序列、分配冲突和 MFT 镜像回退。Windows 样本和复杂属性未测。

## 下一批可独立推进

1. 在 RU02 接口上补 XFS 单卷驱动与独立造样。完整多盘授权与编码变换需单独实现。
2. DI01 增加 MBR、GPT 主备分区及授权内的分区视图。QA03 在隔离普通文件中构造 ext4、XFS、NTFS 样本。
3. XF01、XF02 从卷几何与有效对象开始，随后做删除恢复与反例。先独立运行每条路径，再做 IT01 合并判分。
4. BA02 保留原工具实物和原件的独立对照。待确认项保持未测。尚未证明与旧工具及商业产品功能等价。
