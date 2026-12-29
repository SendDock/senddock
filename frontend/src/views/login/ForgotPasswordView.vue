<script setup lang="ts">
import { ref, onMounted, nextTick } from 'vue'
import { RouterLink } from 'vue-router'
import { Copy, Check } from 'lucide-vue-next'
import { api, ApiError } from '@/api/client'
import AppInput from '@/components/ui/AppInput.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppAlert from '@/components/ui/AppAlert.vue'

const cliCommand = 'docker compose exec senddock senddock-cli admin reset-password --email you@example.com'

const email = ref('')
const loading = ref(false)
const checking = ref(true)
const enabled = ref(false)
const submitted = ref(false)
const error = ref('')
const copied = ref(false)
const cmdRef = ref<HTMLElement | null>(null)
const hasMoreRight = ref(true)

function updateScrollHint() {
    const el = cmdRef.value
    if (!el) return
    hasMoreRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 2
}

async function copyCommand() {
    try {
        await navigator.clipboard.writeText(cliCommand)
        copied.value = true
        setTimeout(() => {
            copied.value = false
        }, 2000)
    } catch {
        copied.value = false
    }
}

onMounted(async () => {
    try {
        const res = await api<{ enabled: boolean }>('/auth/password-reset/status')
        enabled.value = Boolean(res.enabled)
    } catch {
        enabled.value = false
    } finally {
        checking.value = false
        await nextTick()
        updateScrollHint()
    }
})

async function handleSubmit() {
    error.value = ''
    loading.value = true
    try {
        await api('/auth/forgot-password', {
            method: 'POST',
            body: { email: email.value },
        })
        submitted.value = true
    } catch (e) {
        error.value = e instanceof ApiError ? e.message : 'Could not send reset email'
    } finally {
        loading.value = false
    }
}
</script>

<template>
    <div class="min-h-screen flex items-center justify-center bg-zinc-950 px-4">
        <div class="w-full max-w-sm">
            <div class="text-center mb-8">
                <h1 class="text-2xl font-bold text-white">Reset password</h1>
                <p class="text-sm text-zinc-400 mt-2">Recover access to your SendDock account</p>
            </div>

            <div v-if="checking" class="text-center text-sm text-zinc-400">Checking recovery options…</div>

            <div v-else-if="!enabled" class="bg-zinc-900 border border-zinc-800 rounded-xl p-5 space-y-3">
                <p class="text-sm text-zinc-200">
                    Email password recovery is not configured on this self-hosted instance.
                </p>
                <p class="text-xs text-zinc-400">
                    Reset your password from the server using <code class="text-zinc-200">senddock-cli</code>:
                </p>
                <div class="bg-zinc-950 border border-zinc-800 rounded-lg overflow-hidden">
                    <div class="flex items-center justify-between px-3 py-1.5 border-b border-zinc-800/80">
                        <span class="text-[11px] font-mono text-zinc-500">shell</span>
                        <button
                            type="button"
                            @click="copyCommand"
                            class="inline-flex items-center gap-1 text-[11px] text-zinc-400 hover:text-white transition cursor-pointer"
                        >
                            <Check v-if="copied" class="w-3 h-3 text-emerald-400" />
                            <Copy v-else class="w-3 h-3" />
                            <span>{{ copied ? 'Copied' : 'Copy' }}</span>
                        </button>
                    </div>
                    <div class="relative">
                        <pre
                            ref="cmdRef"
                            @scroll="updateScrollHint"
                            class="cli-scroll text-xs px-3 py-2.5 text-zinc-200 overflow-x-scroll"
                        >{{ cliCommand }}</pre>
                        <div
                            v-if="hasMoreRight"
                            class="pointer-events-none absolute inset-y-0 right-0 w-10 bg-gradient-to-l from-zinc-950 via-zinc-950/80 to-transparent"
                        />
                    </div>
                </div>
            </div>

            <div v-else-if="submitted" class="bg-zinc-900 border border-zinc-800 rounded-xl p-5 space-y-3 text-center">
                <p class="text-sm text-zinc-200">
                    If an account exists for <span class="text-white">{{ email }}</span>, a password reset link has been sent.
                </p>
                <p class="text-xs text-zinc-400">
                    The link expires in 30 minutes.
                </p>
            </div>

            <form v-else @submit.prevent="handleSubmit" class="space-y-4">
                <AppAlert v-if="error" :message="error" />
                <AppInput v-model="email" label="Email" type="email" autocomplete="email" placeholder="your@example.com" required />
                <AppButton :loading="loading" class="w-full">
                    {{ loading ? 'Sending…' : 'Send reset link' }}
                </AppButton>
            </form>

            <p class="text-center mt-6">
                <RouterLink to="/login" class="text-xs text-zinc-400 hover:text-white transition">
                    &larr; Back to sign in
                </RouterLink>
            </p>
        </div>
    </div>
</template>

<style scoped>
.cli-scroll {
    scrollbar-width: thin;
    scrollbar-color: #52525b #18181b;
}
.cli-scroll::-webkit-scrollbar {
    height: 6px;
}
.cli-scroll::-webkit-scrollbar-track {
    background: #18181b;
}
.cli-scroll::-webkit-scrollbar-thumb {
    background: #52525b;
    border-radius: 9999px;
}
.cli-scroll::-webkit-scrollbar-thumb:hover {
    background: #71717a;
}
</style>
