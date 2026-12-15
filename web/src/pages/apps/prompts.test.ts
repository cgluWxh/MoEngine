import { describe, expect, it } from 'vitest'
import { createPrompt, ideaPlaceholder, installCommand, publishPrompt } from './prompts'

const origin = 'https://app.example.com'

describe('prompts', () => {
  it('两种提示词都先确认 moe 命令行，再读指南', () => {
    for (const text of [publishPrompt(origin), createPrompt(origin, '记账')]) {
      expect(text).toContain(installCommand)
      expect(text.indexOf('moe version')).toBeLessThan(text.indexOf('moe guide'))
      expect(text).toContain(`moe login ${origin}`)
    }
  })

  it('创建应用的提示词带着用户的描述，没写时用占位', () => {
    expect(createPrompt(origin, '  记录每天喝水量  ')).toMatch(/^帮我做一个记录每天喝水量的网页应用，并发布到我的 MoEngine 平台（https:\/\/app\.example\.com）/)
    expect(createPrompt(origin, '   ')).toContain(`做一个${ideaPlaceholder}的网页应用`)
  })

  it('创建前先商量方案', () => {
    const text = createPrompt(origin, 'x')
    expect(text.indexOf('moe guide talk')).toBeLessThan(text.indexOf('moe init'))
    expect(text).toContain('等我确认后再动手')
  })
})
