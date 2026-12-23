# 资源与维护交接：从用户选择到消息

在 `core/` 执行以下命令。测试用临时节点库、虚构目录与暂停的队列，不启动模型。输出中的 `/example` 是替换后的临时目录，ID 每次生成；不要把示例 ID 复制到自己的节点。

```sh
go test ./internal/lite -count=1 -v -run 'Test(ResourceExamples|ResourceTargets|MaintenanceOwnership|RepairRequiresConfirmation|InvitationIsExactAndRevocable)$'
```

## 资源

1. 资源库独立打开 `report.pdf`。`TestResourceExamples` 经过 `openNode`，检查成员数为零。`moe describe ./report.pdf` 的节点回执形如 `{"resourceId":"res_…","kind":"file","name":"report.pdf","path":"/example/report.pdf","available":true,"description":"","revision":0}`。
2. 在说明对话框保存两行文字，或执行 `printf '答辩参考\n保留原件' | moe describe ./report.pdf --stdin`。再次查询，`revision` 为 1；在已有工作展示后，`moe describe <usageId>` 还能返回 `workingDirectory`、`work`。这是使用来源，不是作者。`maintenanceWorkspace` 是本节点的工作区键，不是可供 Provider 恢复的历史凭证。
3. 输入 `&`，分别选报告、quiz 本体、两份具体题库。界面候选见 `web/src/chat/resourceChoices.ts`。`TestResourceExamples` 以同样的目标走 `chat.send` 两次，断言只排队一次、记录四个目标。下列节选仅缩短了 ID；完整消息见测试的 `queued message`：

```text
[Resource: report.pdf]
> {"resourceId":"res_pdf","kind":"file","name":"report.pdf","path":"/example/report.pdf"}
> Usage notes: "答辩参考\n保留原件"

[Resource: quiz]
> {"resourceId":"res_quiz","kind":"app","name":"quiz","path":"/example"}

[Resource: quiz]
> {"resourceId":"res_quiz","kind":"app","name":"quiz","path":"/example","usageId":"first","cwd":"/example","dataId":"d-first"}

[Resource: quiz]
> {"resourceId":"res_quiz","kind":"app","name":"quiz","path":"/example","usageId":"second","cwd":"/example","dataId":"d-second"}

---

对比两套题库
```

`describe.go:resourceFact` 核对节点对象，`references.go:freezeReferences` 核对来源与登记版本，`referenceBlocks` 负责格式化。提交时固定名称、位置及所选使用的数据身份；不复制文件或 KV，不发送历史和登记版本。按资源 ID 附一次提交时的说明，最多 400 个 Unicode 码点，超出时给出 `"$MOE_CLI" describe <resourceId>` 重查当前全文的命令。空说明省略。引用不改变默认读写位置：`moe kv get answers --local --app quiz --from <usageId>` 单次只读来源，要绑定时才执行 `moe use quiz --from <usageId> --copy` 等命令。已绑定不能覆盖。

## 维护与修复

- 从文件的「关联对话」选择「修改〈应用名〉」。`NewTask.tsx` 取实际打开器，不把文档加进维护工作。移除测试现场后发送，节点在 `chat.send` 重新验证项目，工作目录用登记目录，消息仍有应用本体的 `[Resource: …]` 块。`startMaintenance` 在接收首条消息的事务里登记归属，不写展示。`TestMaintenanceOwnership` 覆盖重复创建、归档和无假展示。
- 保留默认测试卡只发送 `[Test snapshot: …]` 与应用提供的状态，不生成操作授权。主动勾选操作时，`shared.ts:prepareTest` 与 `invitations.go:invite` 核对点击时的实例；`state.go:admit` 生成 `[Test: quiz · … | Instance: … (state get, state set, js)]`，动作取决于实际能力。`moe context` 在原页面、原对话列出邀请；撤销后不再可用。前端 `shared.test.ts` 使用模拟窗口，不是浏览器验收。
- `ask.go:resolveAsk` 先找活跃维护对话，再看独立应用可信展示返回目标，最后推荐新维护。`TestResourceExamples` 打印同一题库建立维护前后的不同推荐；`TestRepairRequiresConfirmation` 验证无来源且未确认时不创建工作。`handoff.go` 负责修复文案；异常报告按数据处理。文件的展示对话不是打开器作者。

## Active 资源

- 判定在前端：`web/src/chat/shared.ts:attend` 记录人最近操作的资源（点击、按键、选中标签，或 iframe 报告的可信手势），`readResources` 只在该会话可访问的资源里取最近一个。左右位置和可见性不进入协议。
- 格式化在 `state.go`，附在已有状态标题后：发送时 `[quiz · … | Active resource at send time]`，`moe context` 为 `| Active resource at query time`。没有新状态时不会为了标注而补发。
- 最近操作的是无关资源时，不提及它，仍标注此前最近操作过的相关资源。

未做真实 Claude、真机、远端断线或跨设备端到端验收。预装文本编辑器及自登记 `open: text` 的文档运行链路依赖预装应用改动；基线内置查看器没有脚本邀请。刷新不续接授权，需重新邀请。没有可靠原制作历史时不猜测作者。
