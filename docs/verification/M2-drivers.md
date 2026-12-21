# RU02 · 文件系统扩展验证

2026-12-21。主程序与教学驱动 [bc4c31c](https://github.com/zorrozou/dre/commit/bc4c31c)，Git tree `c96bd3ea2d119cb1029d68ba6cc8795757eccd16`。远端 Linux amd64，Go 1.26.8、Python 3.14.4。按 [开发指南](../DRIVER_GUIDE.md) 运行 `DRE_REMOTE_LAB=1 scripts/verify-driver.sh` 和带两套输入的完整验证。

| 测试 | 实际观察 |
| --- | --- |
| 仓库外接入 | `example.org/contributor/tinyfs` 通过。仅依赖公共包。内置集合并未被第三方注册改变 |
| 身份与断点 | 版本变更拒绝老计划，停在批次游标 5 后重新打开，从 5 继续到 10。停滞游标拒绝。已识别但不支持的特性标为 partial |
| 名字和映射 | 同号不同快照保留两份。空文件交付可复读。单开文件系统可找回正文。默认不交付 live。限制 docs 不放行 docs2，隐藏名字和父代次未知的别名不放行 |
| 来源 | 非对齐分区、丢失记录、正文缺段、明确零与缺失、地址溢出、未知盘、交换盘序、缺成员、重复键和遍历环通过预设断言 |
| 目录层 | 独立规范化层测试验证 whiteout、opaque、同路径 metacopy、目录合并、缺层和不安全路径。原始 OverlayFS 元数据采集未测 |
| 旧能力 | 24 个 gzip 和 70 个 Lucene CLI 输入、重放、vet、竞态和五目标构建通过。Linux amd64 可执行文件 SHA-256 为 `898d5f99b636765e1ec86831659ac7842dea64c54e9d6fd6a00b21b7470bbfe9` |

当前版本的算法标识为 `recovery/4`，计划 schema 为 2。以上结果来自教学格式和独立测试视图。真实文件系统、真实多盘授权和跨平台设备均需分开验证。引擎内单份作业仍只打开一份普通镜像。目录层的归一化与合并单独执行。
