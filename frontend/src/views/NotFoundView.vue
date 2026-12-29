<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ArrowLeft, Home } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import AppButton from '@/components/ui/AppButton.vue'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const homePath = computed(() => (auth.isAuthenticated ? '/dashboard' : '/login'))
const homeLabel = computed(() => (auth.isAuthenticated ? 'Go to Dashboard' : 'Go to Sign in'))

function goBack() {
    if (window.history.length > 1) {
        router.back()
        return
    }
    router.push(homePath.value)
}

function goHome() {
    router.push(homePath.value)
}
</script>

<template>
    <div class="min-h-screen flex items-center justify-center bg-zinc-950 px-4">
        <div class="w-full max-w-md text-center">
            <div class="inline-flex items-center px-3 py-1 rounded-full text-xs font-mono font-medium bg-emerald-500/10 border border-emerald-500/25 text-emerald-400 mb-6">
                404 · Not found
            </div>

            <h1 class="text-3xl font-bold text-white tracking-tight">Page not found</h1>
            <p class="text-sm text-zinc-400 mt-3 leading-relaxed">
                We couldn't find
                <code class="px-1.5 py-0.5 rounded bg-zinc-900 border border-zinc-800 text-zinc-200 text-xs break-all">{{ route.path }}</code>.
                It may have been moved or the URL might be misspelled.
            </p>

            <div class="mt-8 flex items-center justify-center gap-3">
                <AppButton variant="outline" size="md" class="inline-flex items-center gap-2" @click="goBack">
                    <ArrowLeft class="w-4 h-4" />
                    <span>Go back</span>
                </AppButton>
                <AppButton size="md" class="inline-flex items-center gap-2" @click="goHome">
                    <Home class="w-4 h-4" />
                    <span>{{ homeLabel }}</span>
                </AppButton>
            </div>
        </div>
    </div>
</template>
