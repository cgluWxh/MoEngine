import { useState } from 'react'
import { Tabs } from 'radix-ui'
import { Bot, Sparkles, Terminal } from 'lucide-react'
import { Modal } from '@/ui/Modal'
import { Button } from '@/ui/Button'
import { cn } from '@/ui/cn'
import { CopyButton, inputClass } from '@/ui/misc'
import { createPrompt, installCommand, publishPrompt } from './prompts'

const tabClass =
  'min-h-11 flex-1 cursor-pointer border-b-2 border-transparent px-4 py-3 text-sm font-semibold text-muted transition-colors hover:text-ink-soft data-[state=active]:border-brand data-[state=active]:text-brand-strong'

const promptBox = 'max-h-64 overflow-auto rounded-2xl bg-surface-2 p-3.5 text-[13px] leading-relaxed break-words whitespace-pre-wrap text-ink-soft'

export function NewAppModal({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const [idea, setIdea] = useState('')
  const origin = location.origin
  const create = createPrompt(origin, idea)
  const publish = publishPrompt(origin)
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="新建应用"
      description="应用通过命令行发布。最省事的办法是交给 AI 助手：让它从零做一个，或者把已有的项目发布上来。"
      width={560}
      footer={<Button onClick={() => onOpenChange(false)}>完成</Button>}
    >
      <Tabs.Root defaultValue="create" className="pb-2">
        <Tabs.List className="mb-4 flex border-b border-line" aria-label="新建方式">
          <Tabs.Trigger value="create" className={tabClass}>
            创建应用
          </Tabs.Trigger>
          <Tabs.Trigger value="publish" className={tabClass}>
            已有项目
          </Tabs.Trigger>
        </Tabs.List>

        <Tabs.Content value="create" className="space-y-4 outline-none">
          <section className="space-y-2">
            <h3 className="flex items-center gap-2 text-[15px] font-bold">
              <Sparkles className="size-[18px] text-brand-strong" />
              你想做一个什么应用？
            </h3>
            <textarea
              value={idea}
              onChange={(e) => setIdea(e.target.value)}
              rows={3}
              maxLength={500}
              placeholder="比如：记录每天喝水量、手机上用、每个人的数据分开存"
              className={cn(inputClass, 'h-auto resize-y py-2.5 leading-relaxed md:h-auto')}
              aria-label="应用的描述"
            />
          </section>
          <section className="space-y-2">
            <h3 className="flex items-center gap-2 text-[15px] font-bold">
              <Bot className="size-[18px] text-brand-strong" />
              发给 AI 助手
            </h3>
            <p className="text-[13px] text-muted">
              在一个空目录里打开 Claude Code、Codex 之类的 AI 编程助手，把下面这段话发给它。它会先装好 moe、和你商量方案，再开发和发布，你只需要在浏览器里确认一次登录。
            </p>
            <pre className={promptBox}>{create}</pre>
            <CopyButton text={create} label="复制这段话" />
          </section>
        </Tabs.Content>

        <Tabs.Content value="publish" className="space-y-5 outline-none">
          <section className="space-y-2">
            <h3 className="flex items-center gap-2 text-[15px] font-bold">
              <Bot className="size-[18px] text-brand-strong" />
              交给 AI 助手
            </h3>
            <p className="text-[13px] text-muted">
              在项目目录里打开 AI 编程助手，把下面这段话发给它。它会在没有 moe 命令行时先装好，再读发布指南、写配置、发布，只需要你在浏览器里确认一次登录。
            </p>
            <pre className={promptBox}>{publish}</pre>
            <CopyButton text={publish} label="复制这段话" />
          </section>
          <section className="space-y-2">
            <h3 className="flex items-center gap-2 text-[15px] font-bold">
              <Terminal className="size-[18px] text-brand-strong" />
              自己动手
            </h3>
            <pre className="overflow-x-auto rounded-2xl bg-log-bg p-3.5 font-mono text-[13px] leading-relaxed text-log-ink">{`${installCommand}   # 第一次：安装 moe（之后 moe update 更新）
moe login ${origin}
cd 你的项目
moe guide        # moe.yaml 怎么写
moe deploy`}</pre>
            <CopyButton text={installCommand} label="复制安装命令" />
            <p className="text-[12px] text-muted">支持 Linux 和 macOS（Windows 请用 WSL）。已经装过就跳过第一行。</p>
          </section>
        </Tabs.Content>
      </Tabs.Root>
    </Modal>
  )
}
