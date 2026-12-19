import { createClient } from '/_moe/client.mjs'

const moe = createClient(),
  kv = moe.kv('user')
const questions = [
  ['虚拟语气', 'If I ___ you, I would take the train.', ['am', 'were', 'will be', 'have been'], 1],
  ['现在完成时', 'She has lived here ___ 2019.', ['for', 'during', 'since', 'until'], 2],
  ['非谓语动词', 'I look forward to ___ you again.', ['seeing', 'see', 'saw', 'seen'], 0],
  ['定语从句', 'The woman ___ bicycle was stolen called the police.', ['who', 'whom', 'which', 'whose'], 3],
  ['倒装', 'Never ___ such a beautiful sunset.', ['I saw', 'have I seen', 'I have seen', 'did I seen'], 1],
]
const $ = (selector) => document.querySelector(selector)
const label = (i) => 'ABCD'[i]
const answers = new Map(),
  drafts = new Map()
let index = 0,
  saving = false,
  asking = false
const key = (i) => `english/v1/${i + 1}`
function render() {
  const [topic, question, options, correct] = questions[index],
    chosen = answers.get(index)
  const score = questions.filter((q, i) => answers.get(i) === q[3]).length
  $('#score').textContent = `已答 ${answers.size} / ${questions.length} · 答对 ${score}`
  $('progress').value = answers.size
  $('nav').replaceChildren(
    ...questions.map((q, i) => {
      const b = document.createElement('button')
      b.textContent = String(i + 1)
      b.title = q[0]
      b.setAttribute('aria-current', String(i === index))
      b.onclick = () => go(i)
      return b
    }),
  )
  $('#meta').textContent = `英语 · ${topic} / ${index + 1}`
  $('h2').textContent = question
  $('#answers').replaceChildren(
    ...options.map((option, i) => {
      const b = document.createElement('button'),
        letter = document.createElement('b')
      letter.textContent = label(i)
      b.append(letter, option)
      b.setAttribute('aria-pressed', String(chosen === i))
      b.disabled = saving
      b.onclick = () => choose(i)
      return b
    }),
  )
  $('#result').textContent =
    chosen == null
      ? '选择一个答案，或先问 AI。'
      : chosen === correct
        ? '答对了！'
        : '还差一点，可以改选或问问 AI。'
  $('#result').classList.toggle('wrong', chosen != null && chosen !== correct)
  $('#prev').disabled = index === 0
  $('#next').disabled = index === questions.length - 1
  $('#ask').disabled = asking || saving
  $('#summary').disabled = asking || saving || !answers.size
}
function go(i) {
  index = i
  $('#question').value = drafts.get(i) ?? ''
  $('#status').textContent = ''
  render()
}
$('#prev').onclick = () => go(index - 1)
$('#next').onclick = () => go(index + 1)
$('#question').oninput = (e) => drafts.set(index, e.target.value)
async function choose(value) {
  const i = index
  saving = true
  render()
  $('#save').textContent = '保存中…'
  try {
    await kv.set(key(i), value)
    answers.set(i, value)
    $('#save').textContent = '已保存到本机'
  } catch (e) {
    $('#save').textContent = `未保存：${e.message}`
  } finally {
    saving = false
    render()
  }
}
$('#ask').onclick = () => ask(false)
$('#summary').onclick = () => ask(true)
async function ask(summary) {
  const i = index,
    [topic, question, options] = questions[i],
    chosen = answers.get(i)
  const context = summary
    ? questions.map(([topic, question, options, correct], n) => ({
        topic,
        question,
        answer: options[answers.get(n)] ?? null,
        correct: options[correct],
      }))
    : { topic, question, options, answer: options[chosen] ?? null }
  const message = summary
    ? '请根据本次作答总结薄弱点，建议下一步练习。'
    : $('#question').value.trim() ||
      (chosen == null
        ? '请给我一个思考提示，先不要直接给答案。'
        : '请分析我的选择，解释这道题的语法和易错点。')
  asking = true
  render()
  $('#status').textContent = '正在等待工作台确认…'
  try {
    const result = await moe.chat.request({
      message,
      context,
      ...(summary
        ? { target: 'return' }
        : { target: 'topic', topic: `english:v1:${i}`, title: `第 ${i + 1} 题 · ${topic}` }),
    })
    if (i !== index) return
    $('#status').textContent = {
      accepted: '已提交，请在对话里查看回答。',
      cancelled: '已取消，问题保留。',
      busy: '已有其他提问等待确认。',
      unknown: '结果未确认，请先检查对话。',
    }[result.status]
    if (!summary && result.status === 'accepted' && $('#question').value.trim() === message) {
      drafts.delete(i)
      $('#question').value = ''
    }
  } catch (e) {
    if (i === index) $('#status').textContent = e.message
  } finally {
    asking = false
    render()
  }
}
async function restore() {
  saving = true
  render()
  try {
    for (const entry of await kv.all({ prefix: 'english/v1/' })) {
      const i = questions.findIndex((_, n) => key(n) === entry.key)
      if (i >= 0 && Number.isInteger(entry.value) && entry.value >= 0 && entry.value < 4)
        answers.set(i, entry.value)
    }
  } catch (e) {
    $('#save').textContent = `无法加载：${e.message}`
  } finally {
    saving = false
    render()
  }
}
void restore()
