import { describe, it, expect, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import FileSpeedtest from '@/components/Speedtest/FileSpeedtest.vue'

describe('FileSpeedtest.vue', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    const store = useAppStore()
    store.sessionId = 'test-session'
  })

  function createWrapper(config) {
    const store = useAppStore()
    store.config = config
    return mount(FileSpeedtest)
  }

  // B-06: the relative link used to be built as
  // '/speedtest/file/' + '/' + fileSize + '.test', which produced a
  // doubled slash ('/speedtest/file//1MB.test') and a broken URL.
  it('builds the relative file speedtest link without a doubled slash', () => {
    const wrapper = createWrapper({
      public_ipv4: '',
      public_ipv6: '',
      speedtest_files: ['1MB', '10MB']
    })

    const hrefs = wrapper.findAll('a').map((a) => a.attributes('href'))
    expect(hrefs.length).toBe(2)
    for (const href of hrefs) {
      expect(href).not.toContain('file//')
    }
    expect(hrefs[0]).toBe('./session/test-session/speedtest/file/1MB.test')
    expect(hrefs[1]).toBe('./session/test-session/speedtest/file/10MB.test')
  })

  // B-09: the "no public IP" branch used to be guarded by an extra
  // disjunct on a config field (filetest_follow_domain) that the
  // backend never sends, so the branch was unreachable in the other
  // direction.
  it('renders the relative links when no public IP is known', () => {
    const wrapper = createWrapper({
      public_ipv4: '',
      public_ipv6: '',
      speedtest_files: ['1MB']
    })

    expect(wrapper.findAll('a').length).toBe(1)
    expect(wrapper.html()).toContain('./session/test-session/speedtest/file/1MB.test')
  })

  it('renders the public IP links when a public IPv4 is known', () => {
    const wrapper = createWrapper({
      public_ipv4: '203.0.113.1',
      public_ipv6: '',
      speedtest_files: ['1MB']
    })

    const hrefs = wrapper.findAll('a').map((a) => a.attributes('href'))
    expect(hrefs.length).toBe(1)
    expect(hrefs[0]).toContain('//203.0.113.1')
    expect(hrefs[0]).toContain('/session/test-session/speedtest/file/1MB.test')
    expect(hrefs[0]).not.toContain('file//')
  })

  // The operator can declare the externally reachable address of the
  // server (PUBLIC_BASE_URL). The detected public IP is not reachable
  // from every client -- a server behind NAT, behind a tunnel or behind
  // a CDN answers on its domain -- so the links have to follow the
  // configured address.
  it('uses the configured base URL for the download links', () => {
    const wrapper = createWrapper({
      public_base_url: 'http://als.example.com:8000',
      public_ipv4: '203.0.113.1',
      public_ipv6: '2001:db8::1',
      speedtest_files: ['1MB', '10MB']
    })

    const hrefs = wrapper.findAll('a').map((a) => a.attributes('href'))
    expect(hrefs.length).toBe(2)
    expect(hrefs[0]).toBe('http://als.example.com:8000/session/test-session/speedtest/file/1MB.test')
    expect(hrefs[1]).toBe('http://als.example.com:8000/session/test-session/speedtest/file/10MB.test')
    // The public IP sections are replaced by the configured address.
    expect(wrapper.html()).not.toContain('203.0.113.1')
    expect(wrapper.html()).not.toContain('2001:db8::1')
  })

  it('opens the download links in a new tab', () => {
    const wrapper = createWrapper({
      public_base_url: 'http://als.example.com:8000',
      public_ipv4: '',
      public_ipv6: '',
      speedtest_files: ['1MB']
    })

    const targets = wrapper.findAll('a').map((a) => a.attributes('target'))
    expect(targets.length).toBe(1)
    // "blank" is a *named* browsing context that the second click
    // reuses; the standard value is "_blank".
    expect(targets[0]).toBe('_blank')
  })
})
