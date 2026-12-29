# PF01e　空间、配额和单文件限制

DRE 在运行中遇到写入限制时，返回实际处理阶段和稳定原因码。`run`、`resume` 的退出状态仍为失败。CLI 的标准错误流对三类存储错误只打印 `dre:` 和原因码，Go 调用者可用 `dre.StorageStopCode(err)` 分类，并保留原错误供 `errors.Is` 判断。新代码通过错误链识别原因，不从路径、报错文本或输出量推断。

| `stop_code` | 观察到的限制 | `diagnose.next` | 应核实的项目 |
| --- | --- | --- | --- |
| `storage_full` | ENOSPC | `check_storage_space` | 检查工作区、临时对象和目标所在的存储空间与可用 inode |
| `storage_quota` | EDQUOT | `check_storage_quota` | 检查用户、项目或存储卷配额 |
| `file_size_limit` | EFBIG | `check_file_size_limit` | 检查单个文件上限、进程资源限制以及该输出和检查点大小 |

在 Windows 另识别原生错误 [39、112、223](https://learn.microsoft.com/en-us/windows/win32/debug/system-error-codes--0-499-) 和 [1295](https://learn.microsoft.com/en-us/windows/win32/debug/system-error-codes--1000-1299-)。这些编号只在 Windows 的分类分支解释。混合错误中若另有输出冲突、身份不符或不安全对象，持久化诊断优先提示这些阻断。检查空间无法替代核对原件与输出。

## 出错后如何继续

1. 保存本次标准输出、标准错误和退出状态。区分 `interrupted` 与计划本身的 `budget_exhausted`，特别是 `write_bytes`、`checkpoint_size`。提高计划预算不会消除操作系统限制。
2. 如果本次摘要含 `stop_save_failed=true`，说明保存本次停止信息未获确认。此字段只返回给本次调用者。目录同步时也可能出错，不能据此断言新文件一定不在。[首次创建工作目录或锁的空间错误](PF01-limits.md)会报告 `workspace`。在此之前或尚未绑定旧状态的失败仍可能没有摘要。用 [diagnose](RU03-diagnose.md) 或 `query --stats` 分别检查已持久化状态。不要用旧查询结果覆盖本次失败信息。
3. 先核实工作区和输出，再处理容量与配额。保留完整作业目录和现有交付文件，不手工清理临时物。若保存过可用检查点，输入、目标与计划均保持原样，使用原授权 `resume`，核对 [verify](RU03-verify.md) 的逐件回执。首次保存失败且确认没有状态和交付时，可用原计划重新 `run`。若找不到曾经存在的状态或有不明实物，先保留现场并复核。
4. 当停止信息可以保存时，`stop_phase` 标明实际失败阶段。`phase` 仍为能续跑的已提交位置。交付前后均可中断，已经出现文件但尚无回执的情况不会提前计为成功。

## 在 Linux 测试机验证

- [子进程测试](../../test/storagestop.py)使用 [RLIMIT_FSIZE](https://man7.org/linux/man-pages/man2/getrlimit.2.html) 限定单一子进程的文件大小。只在一次性目录造 45 个短 GZIP 加 1 个大件。分别观察首次保存、校验中断、记录中断原因也失败、单路导出和 4 路导出。未填满磁盘，未更改主机配置。
- 单路和 4 路导出各在限制下再试一次，保住 45 和 44 份已确认回执。解除限制后 5 组均按实物、原件与回执核对全部 46 份。再次续跑核对实物、标识和回执不变，已有交付保持原 inode。
- [故障注入](../../internal/engine/storage_failure_test.go)将 3 类错误分别带入 11 个阶段，包含扫描、校验、预留、写入、发布意图、发布后、回执后和并发暂存。共 33 组，各续跑两次，另跑 6 轮竞态测试。[错误分类](../../internal/engine/storage_stop_test.go)和[状态检查](../../internal/job/storage_status_test.go)覆盖包装错误、错误文本、状态冲突及仅限实时返回的标记。

后续[实际容量与配额测试](PF01-limits.md)覆盖 Linux 私有 tmpfs。宿主机断电及 Windows、macOS 原生运行仍待独立验证。单文件限制在 Linux 实机验证，另外两类使用注入错误。命中某个错误码也不能直接定位具体磁盘。
