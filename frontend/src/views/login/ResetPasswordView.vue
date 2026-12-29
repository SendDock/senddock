<script setup lang="ts">
import { ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { api, ApiError } from '@/api/client'
import { useToastStore } from '@/stores/toast'
import AppInput from '@/components/ui/AppInput.vue'
import AppButton from '@/components/ui/AppButton.vue'
import AppAlert from '@/components/ui/AppAlert.vue'

const route = useRoute()
const router = useRouter()
const toast = useToastStore()

const token = String(route.query.token || '')
const newPassword = ref('')
const confirmPassword = ref('')
const error = ref('')
const loading = ref(false)

async function handleReset() {
    error.value = ''
    if (!token) {
        error.value = 'Missing password reset token'
        return
    }
    if (newPassword.value !== confirmPassword.value) {
        error.value = 'Passwords do not match'
        return
    }

    loading.value = true
    try {
        await api('/auth/reset-password', {
            method: 'POST',
            body: { token, new_password: newPassword.value },
        })
        toast.success('Password updated. Sign in with your new password.')
        router.push('/login')
    } catch (e) {
        error.value = e instanceof ApiError ? e.message : 'Could not reset password'
    } finally {
        loading.value = false
    }
}
</script>

<template>
    <div class="min-h-screen flex items-center justify-center bg-zinc-950 px-4">
        <div class="w-full max-w-sm">
            <div class="text-center mb-8">
                <h1 class="text-2xl font-bold text-white">Choose a new password</h1>
                <p class="text-sm text-zinc-400 mt-2">At least 8 characters with uppercase, a digit, and a symbol</p>
            </div>

            <div v-if="!token" class="bg-zinc-900 border border-zinc-800 rounded-xl p-5 text-center space-y-3">
                <p class="text-sm text-zinc-200">This reset link is missing a token.</p>
                <RouterLink to="/forgot-password" class="text-xs text-white underline">
                    Request a new reset link
                </RouterLink>
            </div>

            <form v-else @submit.prevent="handleReset" class="space-y-4">
                <AppAlert v-if="error" :message="error" />
                <AppInput v-model="newPassword" label="New password" type="password" autocomplete="new-password" placeholder="••••••••" required />
                <AppInput v-model="confirmPassword" label="Confirm password" type="password" autocomplete="new-password" placeholder="••••••••" required />
                <AppButton :loading="loading" class="w-full">
                    {{ loading ? 'Updating…' : 'Update password' }}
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
