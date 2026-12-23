<script setup>
import { useAppStore } from '@/stores/app'
const appStore = useAppStore()

const url = ref(new URL(location.href))
</script>

<template>
  <template v-if="appStore.config.public_base_url">
    <!--
      The operator configured the externally reachable address of this
      server (PUBLIC_BASE_URL). The links use it, because the detected
      public IP is not reachable from every client: a server behind
      NAT, behind a tunnel or behind a CDN answers on its domain, not on
      the address ipify reports.
    -->
    <n-space vertical align="center">
      <h3>{{ $t('file_speedtest') }}</h3>
      <n-space>
        <n-button
          strong
          secondary
          size="small"
          type="info"
          tag="a"
          target="_blank"
          :href="
            appStore.config.public_base_url +
            '/session/' +
            appStore.sessionId +
            '/speedtest/file/' +
            fileSize +
            '.test'
          "
          v-for="fileSize in appStore.config.speedtest_files"
          >{{ fileSize }}</n-button
        >
      </n-space>
    </n-space>
  </template>
  <template v-else-if="appStore.config.public_ipv4 == '' && appStore.config.public_ipv6 == ''">
    <n-space vertical align="center">
      <h3>{{ $t('file_speedtest') }}</h3>
      <n-space>
        <n-button
          strong
          secondary
          size="small"
          type="info"
          tag="a"
          target="_blank"
          :href="'./session/' + appStore.sessionId + '/speedtest/file/' + fileSize + '.test'"
          v-for="fileSize in appStore.config.speedtest_files"
          >{{ fileSize }}</n-button
        >
      </n-space>
    </n-space>
  </template>
  <template v-else>
    <n-space justify="space-evenly">
      <div v-if="appStore.config.public_ipv4">
        <h3 class="text-center">{{ $t('file_ipv4_speedtest') }}</h3>
        <n-space>
          <n-button
            strong
            secondary
            size="small"
            type="info"
            tag="a"
            target="_blank"
            :href="
              url.protocol +
              '//' +
              appStore.config.public_ipv4 +
              ':' +
              url.port +
              '/session/' +
              appStore.sessionId +
              '/speedtest/file/' +
              fileSize +
              '.test'
            "
            v-for="fileSize in appStore.config.speedtest_files"
            >{{ fileSize }}</n-button
          >
        </n-space>
      </div>

      <div v-if="appStore.config.public_ipv6">
        <h3 class="text-center">{{ $t('file_ipv6_speedtest') }}</h3>
        <n-space>
          <n-button
            strong
            secondary
            size="small"
            type="info"
            tag="a"
            target="_blank"
            :href="
              url.protocol +
              '//[' +
              appStore.config.public_ipv6 +
              ']:' +
              url.port +
              '/session/' +
              appStore.sessionId +
              '/speedtest/file/' +
              fileSize +
              '.test'
            "
            v-for="fileSize in appStore.config.speedtest_files"
            >{{ fileSize }}</n-button
          >
        </n-space>
      </div>
    </n-space>
  </template>
</template>
