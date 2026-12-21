# FC03c.5 · Mach-O 和通用二进制

2026-12-21，指定远端 Linux amd64。对应 F016、F017、F018。显式选择 `--driver macho`。按 Apple 的 [Mach-O 载入记录](https://github.com/apple-oss-distributions/xnu/blob/main/EXTERNAL_HEADERS/mach-o/loader.h) 和 [通用二进制头](https://github.com/apple-oss-distributions/cctools/blob/main/include/mach-o/fat.h)检查，使用 LLVM 21.1.8 和 Go 1.26.8 构造与核对测试数据。

## 范围和选择

[扫描](../../internal/carve/scan.go)支持一个驱动使用最多 32 个不同的同宽起始标记，合用预筛、读窗口和候选预算，按位置重排，不依赖变体在注册表中的顺序。这里用六个标记覆盖 32 位、64 位的两种字节序及两种大端容器表。以架构计数排除常规 Java 类文件的同头干扰。

[校验器](../../internal/validate/binary/macho.go)读取段、节、重定位、符号和字符串、动态链接信息等在文件中实际存在的区间。纯内存零段不延长文件。检查外层架构编号、子类、切片对齐和互斥、内层头和载入范围。单独文件的范围截止至最后一段被引用的字节。容器范围采用外表的切片长度。

默认可以取回通用文件和其中独立的架构。限定 `--outer-only` 时，只有可以完整交付的外层才能覆盖内层。损坏目录时不影响独立检查内部文件。仅用内层原件摘要时不会被另一个没有通过摘要的外层隐藏。

## 对照

[测试脚本](../../test/machobjects.py)将单文件和通用文件分成两批。一个容器内部的成功不能代替此文件独立放置的成功。旧工具使用[同一组配置](M3-lengths.md)。每批分别按 4096 字节对齐和首件偏移 79、间隔一字节执行。

| 布局 | 旧工具对齐正确并集 | DRE 对齐 | 旧工具错位正确并集 | DRE 错位 |
| --- | ---: | ---: | ---: | ---: |
| 单架构，合计 2354446 字节 | 0/6 | 6/6 | 0/6 | 6/6 |
| 通用文件，不计内层 | 2/3 | 3/3 | 0/3 | 3/3 |

单架构含四种受控目标文件和两个 Darwin 交叉编译结果。旧版默认在对齐样本生成四个空文件。六份原件另用 llvm-readobj 检查。llvm-lipo 合成 2357938 字节的通用文件，再拆出 x86_64 与 arm64 核对原件。另外两件大小为 8937 和 12997 字节。最后一件是倒序的 64 位表，包含三个架构。三件合计有七个切片，另外验证各自输出的摘要。

测试 15 处单文件和 7 处容器变异、Java 开头排除、首成员头消失、缺段交付、按原件摘要选择、相邻和 4 MiB 窗口交界。另用 [debug/macho](../../internal/validate/binary/macho_test.go) 打开合成的双架构文件。扫描和解析各完成 50 万次随机输入，32 轮竞态通过。

## 限制

结果为 `structured`，不验证执行行为、签名或正文身份。通用表最多 32 份架构，单架构最多 65536 个载入命令，命令表不超过 8 MiB。未知命令、文件集、非标准打包、未引用的外加尾部、分散在不同区域的片段仍需额外证据。没有 macOS 实机运行数据。

```sh
export DRE_REMOTE_LAB=1
scripts/verify.sh
DRE_LLVM=1 DRE_EXE=1 python3 test/machobjects.py "$DRE" "$LEGACY_FILE_CARVER" "$NEW_PRIVATE_EVIDENCE"
go test ./internal/validate/binary -run '^$' -fuzz '^FuzzMach$' -parallel=8 -fuzztime=500000x
go test ./internal/carve -run '^$' -fuzz '^FuzzProbeWindow$' -parallel=8 -fuzztime=500000x
go test -race -count=32 ./internal/validate/binary ./internal/carve
```

扩展测试需 Go、llvm-lipo 和 llvm-readobj。仓库不保存生成的程序和原始输出。
