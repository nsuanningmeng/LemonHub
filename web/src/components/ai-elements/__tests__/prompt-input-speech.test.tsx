/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createRef } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import {
  PromptInput,
  PromptInputProvider,
  PromptInputSpeechButton,
  PromptInputTextarea,
} from '../prompt-input'

afterEach(() => {
  vi.unstubAllGlobals()
})

class SpeechSession extends EventTarget {
  static current: SpeechSession

  constructor() {
    super()
    SpeechSession.current = this
  }

  start() {
    this.dispatchEvent(new Event('start'))
  }

  stop() {
    this.dispatchEvent(new Event('end'))
  }

  onresult?: (event: Event) => void

  report(resultIndex: number, ...transcripts: string[]) {
    const results = transcripts.map((transcript) =>
      Object.assign([{ transcript }], { isFinal: true })
    )
    const event = Object.assign(new Event('result'), { resultIndex, results })
    act(() => {
      this.dispatchEvent(event)
      this.onresult?.(event)
    })
  }
}

test('continuous speech adds only new final results to the submitted provider text', async () => {
  vi.stubGlobal('SpeechRecognition', SpeechSession)
  const user = userEvent.setup()
  const onSubmit = vi.fn()
  const textareaRef = createRef<HTMLTextAreaElement>()
  render(
    <PromptInputProvider initialInput='search'>
      <PromptInput onSubmit={onSubmit}>
        <PromptInputTextarea aria-label='Prompt' ref={textareaRef} />
        <PromptInputSpeechButton
          aria-label='Dictate'
          textareaRef={textareaRef}
        />
      </PromptInput>
    </PromptInputProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Dictate' }))
  const input = screen.getByRole('textbox', { name: 'Prompt' })
  SpeechSession.current.report(0, 'first')
  SpeechSession.current.report(1, 'first', 'second')
  expect(input).toHaveValue('search first second')
  await user.click(input)
  await user.keyboard('{Enter}')
  await waitFor(() =>
    expect(onSubmit).toHaveBeenCalledWith(
      { text: 'search first second', files: [] },
      expect.anything()
    )
  )
})

test('removing the speech button prevents late results from editing the remaining draft', async () => {
  vi.stubGlobal('SpeechRecognition', SpeechSession)
  const user = userEvent.setup()
  const onTranscriptionChange = vi.fn()
  const textareaRef = createRef<HTMLTextAreaElement>()
  const input = (
    <textarea aria-label='Draft' defaultValue='original' ref={textareaRef} />
  )
  const { rerender } = render(
    <>
      {input}
      <PromptInputSpeechButton
        aria-label='Dictate'
        textareaRef={textareaRef}
        onTranscriptionChange={onTranscriptionChange}
      />
    </>
  )
  await user.click(screen.getByRole('button', { name: 'Dictate' }))
  const session = SpeechSession.current
  rerender(input)
  session.report(0, 'late')
  expect(screen.getByRole('textbox', { name: 'Draft' })).toHaveValue('original')
  expect(onTranscriptionChange).not.toHaveBeenCalled()
})

test('a new transcription callback receives ongoing speech without restarting dictation', async () => {
  vi.stubGlobal('SpeechRecognition', SpeechSession)
  const user = userEvent.setup()
  const original = vi.fn()
  const latest = vi.fn()
  const textareaRef = createRef<HTMLTextAreaElement>()
  const draft = (onChange: (text: string) => void) => (
    <>
      <textarea aria-label='Draft' ref={textareaRef} />
      <PromptInputSpeechButton
        aria-label='Dictate'
        textareaRef={textareaRef}
        onTranscriptionChange={onChange}
      />
    </>
  )
  const { rerender } = render(draft(original))
  await user.click(screen.getByRole('button', { name: 'Dictate' }))
  const session = SpeechSession.current
  rerender(draft(latest))
  session.report(0, 'updated')
  expect(latest).toHaveBeenCalledWith('updated')
  expect(original).not.toHaveBeenCalled()
})
