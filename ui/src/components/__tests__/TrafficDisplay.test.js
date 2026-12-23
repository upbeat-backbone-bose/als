import { describe, it, expect, vi, beforeEach } from 'vitest'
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

import TrafficDisplay from '@/components/TrafficDisplay.vue'

// The component subscribes to the two server-sent events that carry the
// interface counters. The payload of InterfaceTraffic is a comma separated
// string -- the counters therefore arrive as strings, which is exactly the
// case the formatter used to reject.
describe('TrafficDisplay.vue', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('renders the counters of an InterfaceTraffic event', async () => {
    const store = useAppStore()
    const wrapper = mount(TrafficDisplay)

    // eth0, timestamp, rx bytes, tx bytes
    store.source.dispatchEvent('InterfaceTraffic', 'eth0,1700000000,11283876317,23333205461')
    await wrapper.vm.$nextTick()

    const text = wrapper.text().replace(/\s+/g, ' ')
    expect(text).toContain('eth0')
    // 11283876317 bytes = 10.51 GiB, 23333205461 bytes = 21.73 GiB
    expect(text).toContain('10.51 GB')
    expect(text).toContain('21.73 GB')
    // Regression guard: the counters arrive as strings, and the formatter
    // used to reject every non-number -- the card showed "0 Bytes" for
    // both directions.
    expect(text).not.toContain('0 Bytes')
  })

  it('renders the counters of an InterfaceCache event', async () => {
    const store = useAppStore()
    const wrapper = mount(TrafficDisplay)

    const payload = JSON.stringify({
      2: {
        InterfaceName: 'eth0',
        LastCacheTime: '2026-12-23T00:00:00Z',
        Caches: [[1700000000, 11283876317, 23333205461]]
      }
    })
    store.source.dispatchEvent('InterfaceCache', payload)
    await wrapper.vm.$nextTick()

    const text = wrapper.text().replace(/\s+/g, ' ')
    expect(text).toContain('10.51 GB')
    expect(text).toContain('21.73 GB')
  })
})
