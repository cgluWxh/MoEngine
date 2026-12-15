import { Bot, Terminal } from 'lucide-react'
import { Modal } from '@/ui/Modal'
import { Button } from '@/ui/Button'
import { CopyButton } from '@/ui/misc'

/** 发给 AI 助手的提示词：让它先读 moe guide，再用 moe 命令发布。 */
export const aiPrompt = (origin: string) =>
  `请帮我把当前项目发布到我的 MoEngine 平台（${origin}）。

1. 先运行 \`moe guide\`，阅读发布指南（moe.yaml 的写法、命令流程、注意事项）。
2. 运行 \`moe login ${origin}\`：它会打印一个网址和登录码，请把它们告诉我，我在浏览器里确认。
3. 根据项目内容写好 moe.yaml（需要构建的写上 build，纯静态网站写 static）。
4. 运行 \`moe deploy\` 发布，再用 \`moe status\`、\`moe logs\` 检查结果，有问题请修复后重新发布。

如果这台电脑上没有 \`moe\` 命令，请先告诉我，不要自己下载来路不明的程序。`

export function NewAppModal({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const prompt = aiPrompt(location.origin)
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="发布一个新应用"
      description="应用通过命令行发布。最省事的办法是把项目交给 AI 助手。"
      width={560}
      footer={<Button onClick={() => onOpenChange(false)}>完成</Button>}
    >
      <div className="space-y-5 pb-2">
        <section className="space-y-2">
          <h3 className="flex items-center gap-2 text-[15px] font-bold">
            <Bot className="size-[18px] text-brand-strong" />
            交给 AI 助手
          </h3>
          <p className="text-[13px] text-muted">
            在项目目录里打开 Claude Code、Codex 之类的 AI 编程助手，把下面这段话发给它。它会读发布指南、写配置、发布，只需要你在浏览器里确认一次登录。
          </p>
          <pre className="max-h-72 overflow-auto rounded-2xl bg-surface-2 p-3.5 text-[13px] leading-relaxed break-words whitespace-pre-wrap text-ink-soft">{prompt}</pre>
          <CopyButton text={prompt} label="复制这段话" />
        </section>
        <section className="space-y-2">
          <h3 className="flex items-center gap-2 text-[15px] font-bold">
            <Terminal className="size-[18px] text-brand-strong" />
            自己动手
          </h3>
          <pre className="overflow-x-auto rounded-2xl bg-log-bg p-3.5 font-mono text-[13px] leading-relaxed text-log-ink">{`moe login ${location.origin}
cd 你的项目
moe guide        # moe.yaml 怎么写
moe deploy`}</pre>
        </section>
      </div>
    </Modal>
  )
}
