import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { isPubliclyReachableUrl } from '@/utils/publicUrl'

export const useAppStore = defineStore('app', () => {
    const deploymentMode = ref('self-hosted')
    const setupRequired = ref(false)
    const publicUrl = ref('')
    const sessionIdleTimeoutMinutes = ref(120)
    const templateLibraryEnabled = ref(true)
    const checked = ref(false)
    const returnPath = ref('/dashboard')

    const publicUrlIsReachable = computed(() => isPubliclyReachableUrl(publicUrl.value))
    const returnLabel = computed(() => {
        if (returnPath.value.startsWith('/projects/')) return 'Back to project'
        if (returnPath.value.startsWith('/workspaces/')) return 'Back'
        return 'Projects'
    })

    return {
        deploymentMode,
        setupRequired,
        publicUrl,
        sessionIdleTimeoutMinutes,
        templateLibraryEnabled,
        checked,
        returnPath,
        returnLabel,
        publicUrlIsReachable,
    }
})
