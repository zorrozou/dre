# FC04i　Java 类文件

[首版 F015](../ACCEPTANCE.md) · [引擎](../../internal/validate/binary/class.go) · [目录对照与变异](../../internal/validate/binary/class_test.go) · [逐字节交付](../../test/javaclasses.py) · [逻辑文件](../../test/streams.py)

## 适用场景

误删的编译产物在未分配空间仍保留连续字节时，选 `--driver class`。对文件系统找回的文件用 `--check-stream class`。需要同时检查通用 Mach-O 时可以再选 `macho`。这些入口均须显式选择。不会按类内声明写入文件路径，不加载、执行或反编译文件。

按 [Java 虚拟机规范第 4 章](https://docs.oracle.com/javase/specs/jvms/se26/html/jvms-4.html) 核对版本、常量槽、修改版 UTF-8、引用类型、接口、字段、方法和属性。按 Code 结构、异常范围、引导方法索引与模块引用检查已知表。对其他属性只依已声明的长度跳过。类文件从 45.3 到主版本 70，56 及以上次版本仅接受 0 或 65535。前四字节和通用 Mach-O 重合，读取版本或架构数再分流。常量区检查上限 64 MiB，属性表项累计上限 1,048,576，同时受单件和读取预算限制。

**结论上限为 `structured`。** 能确定表的末尾不保证指令正确、可加载或来源可信。未知属性或代码内部有可定位的缺口时只交付授权的可读片段。关键结构缺失、长度越界、引用错误时不交付整件。此入口不解包 JAR，也不假设文件名、路径和版本。

## 2026-12-28 指定 Linux amd64 实验机

| 独立目录来源 | 类文件数 | 明文字节 | 出现的主版本 |
| --- | ---: | ---: | --- |
| hadoop-client-api 3.5.0 | 8,908 | 55,895,613 | 61 |
| hadoop-client-runtime 3.5.0 | 17,740 | 69,717,553 | 49、50、51、52、55、61、65 |
| hadoop-hdfs 3.5.0 | 2,349 | 17,606,427 | 61 |
| 合计 | 28,997 | 143,219,593 | 7 种 |

以 ZIP 目录、解压长度和 CRC 为独立参照，逐项加 7 字节前缀和非零后缀，28,997 项终点均与目录一致。这里计算的是条目数，未对跨包同内容去重，亦未把它们当成同等数量的磁盘恢复实验。

- 从每包取 12 项，另造 27 个独立样本。共 63 件 185,844 字节。DRE 在对齐、错位、紧邻三组各精确交付 63 件。旧版同镜像默认及五种块大小在对齐和错位两组各精确命中 0 件。旧版对齐默认输出 58 件包含原文且附加尾零，单独计为发现。
- 拒绝导出 25 个不支持或损坏的对象，另核对截断、记录上限、错位窗口、双驱动顺序、嵌套筛选和缺一个字节的正文。按整件摘要选择时不交付缺字节的对象。
- 71 件合计 11,340 字节跨四来源条带。第 64 个候选后中断，接续与直接运行均精确交付 71 件。再接续不新增文件。9 类 140 条记录在直读和 SquashFS 解码后范围与等级相同，外层只交付一次。
- `FuzzJavaClass` 在指定机执行 300,000 次，检查范围、错误和结论等级。上述样本不等于任意损坏输入或任意版本均能恢复。

## 复验

仅在实验机设置 `DRE_REMOTE_LAB=1`。常规检查已接入 `scripts/verify.sh`。独立材料使用上述三份公开包所在目录，复验输出只记录计数、版本和长度。`DRE_RESTART_TEST` 指向同一份代码构建的作业测试程序。

```sh
DRE_CLASS_JARS="$JARS" go test -count=1 -v -run='^(TestClassFromJars|TestJavaTable)$' ./internal/validate/binary
DRE_CLASS_JARS="$JARS" python3 test/javaclasses.py "$DRE" "$OLD"
go test ./internal/validate/binary -run='^$' -fuzz='^FuzzJavaClass$' -parallel=5 -fuzztime=300000x
python3 test/streams.py "$DRE" "$DRE_RESTART_TEST"
```
