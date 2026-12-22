import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { useAppStore } from '@/stores/app'

// The real chart library needs a DOM element to render into and blows up
// under jsdom, so the whole module is replaced by a no-op component.
vi.mock('vue3-apexcharts', () => ({
  default: {
    template: '<div />',
    methods: {
      updateOptions() {},
      updateSeries() {}
    }
  }
}))

import Librespeed from '@/components/Speedtest/Librespeed.vue'

// The component drives the librespeed worker through a Web Worker and
// renders two ApexCharts instances. Both are stubbed so the test can assert
// on the wiring the worker receives (test order, probe URL) and on the
// rendered ping/jitter values instead of on chart internals.
class FakeWorker {
  constructor(url) {
    this.url = url
    this.messages = []
    this.terminated = false
    FakeWorker.instances.push(this)
  }

  postMessage(message) {
    this.messages.push(message)
  }

  terminate() {
    this.terminated = true
  }

  // Simulates a status message coming back from the worker.
  emit(payload) {
    this.onmessage({ data: JSON.stringify(payload) })
  }

  get startSettings() {
    const message = this.messages.find((m) => m.startsWith('start '))
    return message ? JSON.parse(message.slice('start '.length)) : null
  }
}
FakeWorker.instances = []

describe('Librespeed.vue', () => {
  beforeEach(() => {
    // The component polls the worker every 200ms; fake timers keep that
    // interval from outliving the test.
    vi.useFakeTimers()
    FakeWorker.instances = []
    global.Worker = FakeWorker
    setActivePinia(createPinia())
    const store = useAppStore()
    store.sessionId = 'test-session'
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  function createWrapper() {
    return mount(Librespeed)
  }

  it('runs the ping stage first and probes the /empty endpoint', async () => {
    const wrapper = createWrapper()
    await wrapper.find('button').trigger('click')

    const worker = FakeWorker.instances[0]
    expect(worker).toBeDefined()

    const settings = worker.startSettings
    expect(settings.test_order).toBe('P_D_U')
    expect(settings.url_ping).toBe('./session/test-session/speedtest/empty')
    expect(settings.url_dl).toBe('./session/test-session/speedtest/download')
    expect(settings.url_ul).toBe('./session/test-session/speedtest/upload')
  })

  it('renders the ping and jitter values reported by the worker', async () => {
    const wrapper = createWrapper()
    await wrapper.find('button').trigger('click')

    FakeWorker.instances[0].emit({
      testState: 2,
      pingStatus: '12.34',
      jitterStatus: '1.23'
    })
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('12.34 ms')
    expect(wrapper.text()).toContain('1.23 ms')
  })

  it('shows a failed probe without a millisecond suffix', async () => {
    const wrapper = createWrapper()
    await wrapper.find('button').trigger('click')

    FakeWorker.instances[0].emit({
      testState: 2,
      pingStatus: 'Fail',
      jitterStatus: 'Fail'
    })
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('Fail')
    expect(wrapper.text()).not.toContain('Fail ms')
  })

  // B-14: the component started a Web Worker and a 200ms status ticker
  // but never cleaned them up on unmount, so both kept running after
  // the component was gone.
  it('terminates the worker and clears the ticker when unmounted', async () => {
    const wrapper = createWrapper()
    await wrapper.find('button').trigger('click')

    const worker = FakeWorker.instances[0]
    expect(worker).toBeDefined()
    expect(vi.getTimerCount()).toBeGreaterThan(0)

    wrapper.unmount()

    expect(worker.terminated).toBe(true)
    expect(worker.messages).toContain('abort')
    expect(vi.getTimerCount()).toBe(0)
  })
})
