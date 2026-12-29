<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter, useRoute } from 'vue-router'
import { login } from '../api/auth'
import { HttpError } from '../api/http'
import { onboardingLoginTarget } from '../composables/useOnboarding'
import { useSessionStore } from '../stores/session'
import PlatformLoginEntry from '../components/auth/PlatformLoginEntry.vue'
import { useLoginViewport } from '../composables/useLoginViewport'
import brandLogo from '../assets/logo.png'

const router = useRouter()
const route = useRoute()
const sessionStore = useSessionStore()
const { t } = useI18n()

const username = ref('')
const password = ref('')
const showPassword = ref(false)
const loading = ref(false)

// Field-level errors
const usernameError = ref('')
const passwordError = ref('')

// Banner-level error (shown for 401 / 429 / network)
const bannerError = ref('')

// Whether this is a lockout (429)
const isLockedOut = ref(false)

function clearErrors(): void {
  usernameError.value = ''
  passwordError.value = ''
  bannerError.value = ''
  isLockedOut.value = false
}

function validate(): boolean {
  clearErrors()
  let ok = true
  if (!username.value.trim()) {
    usernameError.value = t('login.errUsername')
    ok = false
  }
  if (!password.value) {
    passwordError.value = t('login.errPassword')
    ok = false
  }
  return ok
}

async function handleSubmit(): Promise<void> {
  if (!validate()) return
  loading.value = true
  clearErrors()

  try {
    const user = await login(username.value.trim(), password.value)
    // Prime the session cache so the route guard sees the fresh login
    // instead of the stale "unauthenticated" result from app startup.
    sessionStore.setUser(user)
    await router.replace(await onboardingLoginTarget(route.query.redirect))
  } catch (err) {
    if (err instanceof HttpError) {
      if (err.status === 429) {
        isLockedOut.value = true
        bannerError.value = err.apiError?.message ?? t('login.errLockout')
      } else if (err.status === 401) {
        bannerError.value = err.apiError?.message ?? t('login.errCredentials')
        passwordError.value = t('login.errCheckCredentials')
      } else if (err.status === 0) {
        // Network error — backend may not be up
        bannerError.value = t('login.errNetwork')
      } else {
        bannerError.value = err.apiError?.message ?? t('login.errGeneric', { status: err.status })
      }
    } else {
      bannerError.value = t('login.errUnknown')
    }
  } finally {
    loading.value = false
  }
}

const canSubmit = computed(() => !loading.value && !isLockedOut.value)

// ─── 沉浸式氛围:低频/低开销粒子 + 节流指针视差(尊重 prefers-reduced-motion) ────
// 全部自包含、无外部资源(self-hosted「数据不出网」铁律):字体用项目 token,粒子用 canvas。
const particlesCanvas = ref<HTMLCanvasElement | null>(null)
const cardShell = ref<HTMLElement | null>(null)
let cleanupLoginFx: (() => void) | null = null

interface Particle {
  x: number
  y: number
  r: number
  vx: number
  vy: number
  a: number
  sprite: number
}

onMounted(() => {
  const reduceQuery = window.matchMedia('(prefers-reduced-motion: reduce)')
  const shell = cardShell.value

  // 指针视差:rAF 节流,仅精细指针设备启用;低端/触摸/减少动态效果时不绑定。
  let parallaxRaf = 0
  let pendingX = 0
  let pendingY = 0
  const onPointerMove = (e: PointerEvent): void => {
    if (reduceQuery.matches || e.pointerType === 'touch') return
    pendingX = e.clientX / window.innerWidth - 0.5
    pendingY = e.clientY / window.innerHeight - 0.5
    if (parallaxRaf) return
    parallaxRaf = window.requestAnimationFrame(() => {
      parallaxRaf = 0
      if (!shell) return
      shell.style.transform = `perspective(1200px) rotateY(${pendingX * 3}deg) rotateX(${-pendingY * 3}deg)`
    })
  }
  if (shell && window.matchMedia('(hover: hover) and (pointer: fine)').matches) {
    window.addEventListener('pointermove', onPointerMove, { passive: true })
  }

  const cv = particlesCanvas.value
  const ctx = cv?.getContext('2d', { alpha: true })
  let w = 0
  let h = 0
  let parts: Particle[] = []
  let running = false
  let rafId = 0
  let lastFrame = 0
  const FRAME_INTERVAL = 1000 / 30
  // 与 logo.png 两色一致：橙 #F39800 / 红 #E60012 (RGB 分量,便于 rgba 渐变透明度)
  const palette = ['243,152,0', '230,0,18']

  // 将每个色相的发光粒子预渲染到小 sprite,避免逐帧 shadowBlur 的软件绘制开销。
  const sprites: HTMLCanvasElement[] = []
  if (ctx) {
    for (const rgb of palette) {
      const size = 32
      const sprite = document.createElement('canvas')
      sprite.width = size
      sprite.height = size
      const g = sprite.getContext('2d')
      if (g) {
        const grad = g.createRadialGradient(size / 2, size / 2, 0, size / 2, size / 2, size / 2)
        grad.addColorStop(0, `rgba(${rgb},1)`)
        grad.addColorStop(0.28, `rgba(${rgb},0.78)`)
        grad.addColorStop(1, `rgba(${rgb},0)`)
        g.fillStyle = grad
        g.fillRect(0, 0, size, size)
      }
      sprites.push(sprite)
    }
  }

  const makeParticle = (): Particle => ({
    x: Math.random() * w,
    y: Math.random() * h,
    r: Math.random() * 1.4 + 0.5,
    vx: (Math.random() - 0.5) * 0.18,
    vy: -(Math.random() * 0.35 + 0.08),
    a: Math.random() * 0.45 + 0.15,
    sprite: Math.floor(Math.random() * palette.length),
  })

  const onResize = (): void => {
    if (!cv) return
    w = cv.width = window.innerWidth
    h = cv.height = window.innerHeight
    const count = reduceQuery.matches ? 0 : Math.max(6, Math.min(24, Math.floor((w * h) / 72000)))
    parts = Array.from({ length: count }, makeParticle)
  }

  const draw = (): void => {
    if (!ctx) return
    ctx.clearRect(0, 0, w, h)
    for (const p of parts) {
      p.x += p.vx
      p.y += p.vy
      if (p.y < -12) {
        p.y = h + 12
        p.x = Math.random() * w
      }
      if (p.x < -12) p.x = w + 12
      if (p.x > w + 12) p.x = -12
      const glow = p.r * 8
      ctx.globalAlpha = p.a
      const sprite = sprites[p.sprite]
      if (sprite) ctx.drawImage(sprite, p.x - glow / 2, p.y - glow / 2, glow, glow)
    }
    ctx.globalAlpha = 1
  }

  const frame = (ts: number): void => {
    if (!running) return
    rafId = window.requestAnimationFrame(frame)
    if (document.hidden) return
    if (ts - lastFrame < FRAME_INTERVAL) return
    lastFrame = ts
    draw()
  }

  const start = (): void => {
    if (running || reduceQuery.matches || document.hidden || !cv || !ctx || parts.length === 0) return
    running = true
    lastFrame = 0
    rafId = window.requestAnimationFrame(frame)
  }

  const stop = (): void => {
    running = false
    if (rafId) {
      window.cancelAnimationFrame(rafId)
      rafId = 0
    }
  }

  const onVisibilityChange = (): void => {
    if (document.hidden) stop()
    else start()
  }
  const onReduceChange = (): void => {
    if (reduceQuery.matches) {
      stop()
      if (ctx) ctx.clearRect(0, 0, w, h)
    } else {
      onResize()
      start()
    }
  }

  onResize()
  window.addEventListener('resize', onResize)
  document.addEventListener('visibilitychange', onVisibilityChange)
  reduceQuery.addEventListener?.('change', onReduceChange)
  start()

  cleanupLoginFx = () => {
    stop()
    if (parallaxRaf) window.cancelAnimationFrame(parallaxRaf)
    window.removeEventListener('pointermove', onPointerMove)
    window.removeEventListener('resize', onResize)
    document.removeEventListener('visibilitychange', onVisibilityChange)
    reduceQuery.removeEventListener?.('change', onReduceChange)
    if (shell) shell.style.transform = ''
  }
})

onBeforeUnmount(() => {
  cleanupLoginFx?.()
  cleanupLoginFx = null
})

const platformSpace = ref(0)
const { overflow: platformOverflow, minHeight: platformMinHeight, cardTop: platformCardTop } = useLoginViewport(cardShell, platformSpace)
</script>

<template>
  <div class="login-page" :class="{ 'login-page--overflow': platformOverflow }" :style="{ '--login-scroll-height': platformMinHeight, '--login-card-top': platformCardTop }">
    <!-- animated aurora background -->
    <div class="aurora" aria-hidden="true">
      <span class="blob b1" />
      <span class="blob b2" />
      <span class="blob b3" />
      <span class="blob b4" />
      <span class="blob b5" />
    </div>
    <canvas ref="particlesCanvas" class="particles" aria-hidden="true" />

    <!-- top-left brand -->
    <div class="brand">
      <img class="brand-logo" :src="brandLogo" alt="" aria-hidden="true" draggable="false" />
      <div class="brand-text">
        <div class="brand-name">P<span class="brand-name__cd">CD</span></div>
        <div class="brand-sub">from pipewright</div>
      </div>
    </div>

    <!-- glass card -->
    <div class="wrap">
      <div ref="cardShell" class="card-shell">
        <div class="card" role="main">
          <div class="card__pool" aria-hidden="true" />

          <span class="eyebrow"><span class="eyebrow__dot" aria-hidden="true" />{{ t('login.eyebrow') }}</span>
          <h1 class="headline">
            {{ t('login.headlineWelcome') }}<br />{{ t('login.headlineEnter') }}
            <span class="headline__grad">{{ t('login.headlineWord') }}</span>{{ t('login.headlinePunct') }}
          </h1>
          <p class="lede">{{ t('login.lede') }}</p>

          <form class="login-form" novalidate :aria-label="t('login.formAria')" @submit.prevent="handleSubmit">
            <!-- Banner error (401 / 429 / network) -->
            <div
              v-if="bannerError"
              class="banner"
              :class="{ 'banner--locked': isLockedOut }"
              role="alert"
              aria-live="assertive"
            >
              <span class="banner__icon" aria-hidden="true">{{ isLockedOut ? '⊘' : '⚠' }}</span>
              <span>{{ bannerError }}</span>
            </div>

            <!-- Username field -->
            <div class="field">
              <label class="field__label" for="username">{{ t('login.account') }}</label>
              <div class="inwrap" :class="{ 'inwrap--error': usernameError }">
                <span class="inwrap__ic" aria-hidden="true">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
                    <circle cx="12" cy="8" r="4" />
                    <path d="M4 21c0-4 4-6 8-6s8 2 8 6" />
                  </svg>
                </span>
                <input
                  id="username"
                  v-model="username"
                  class="field__input"
                  type="text"
                  autocomplete="username"
                  autocorrect="off"
                  autocapitalize="off"
                  spellcheck="false"
                  placeholder="admin"
                  :disabled="loading || isLockedOut"
                  :aria-invalid="usernameError ? 'true' : undefined"
                  :aria-describedby="usernameError ? 'username-err' : undefined"
                  @input="usernameError = ''"
                />
              </div>
              <span v-if="usernameError" id="username-err" class="field__error" role="alert">{{
                usernameError
              }}</span>
            </div>

            <!-- Password field -->
            <div class="field">
              <label class="field__label" for="password">{{ t('login.password') }}</label>
              <div class="inwrap" :class="{ 'inwrap--error': passwordError }">
                <span class="inwrap__ic" aria-hidden="true">
                  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
                    <rect x="4" y="11" width="16" height="9" rx="2" />
                    <path d="M8 11V7a4 4 0 0 1 8 0v4" />
                  </svg>
                </span>
                <input
                  id="password"
                  v-model="password"
                  class="field__input"
                  :type="showPassword ? 'text' : 'password'"
                  autocomplete="current-password"
                  placeholder="••••••••••••"
                  :disabled="loading || isLockedOut"
                  :aria-invalid="passwordError ? 'true' : undefined"
                  :aria-describedby="passwordError ? 'password-err' : undefined"
                  @input="passwordError = ''"
                />
                <button
                  type="button"
                  class="reveal"
                  :aria-label="showPassword ? t('login.hidePassword') : t('login.showPassword')"
                  @click="showPassword = !showPassword"
                >
                  <svg
                    v-if="!showPassword"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="1.8"
                  >
                    <path d="M2 12s4-7 10-7 10 7 10 7-4 7-10 7-10-7-10-7z" />
                    <circle cx="12" cy="12" r="3" />
                  </svg>
                  <svg v-else viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
                    <path d="M2 12s4-7 10-7a9.7 9.7 0 0 1 5 1.3M22 12s-4 7-10 7a9.7 9.7 0 0 1-5-1.3" />
                    <path d="M4 4l16 16" />
                  </svg>
                </button>
              </div>
              <span v-if="passwordError" id="password-err" class="field__error" role="alert">{{
                passwordError
              }}</span>
            </div>

            <button
              type="submit"
              class="submit"
              :disabled="!canSubmit"
              :aria-busy="loading"
            >
              <span class="submit__shine" aria-hidden="true" />
              <span v-if="loading" class="spinner" aria-hidden="true" />
              <span>{{ loading ? t('login.connecting') : t('login.enter') }}</span>
              <svg
                v-if="!loading"
                class="submit__arrow"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2.4"
                stroke-linecap="round"
                stroke-linejoin="round"
              >
                <path d="M5 12h14M13 6l6 6-6 6" />
              </svg>
            </button>
          </form>
        </div>
        <PlatformLoginEntry @space="platformSpace = $event" />
      </div>
    </div>

    <!-- bottom trust bar -->
    <div class="trust" aria-hidden="true">
      <span>{{ t('login.trustSelfHosted') }}</span><span class="trust__s">·</span>
      <span>{{ t('login.trustNoEgress') }}</span><span class="trust__s">·</span>
      <span>{{ t('login.trustSingleBinary') }}</span>
    </div>
  </div>
</template>

<style scoped>
/* 沉浸式深色驾驶舱面:固定深色调,不随全局浅/深主题翻转(登录是 pre-auth 独立场景)。
   所有色值显式写死、字体走项目 token,无任何外部资源(self-hosted「数据不出网」)。 */
.login-page {
  /* 以 logo.png 的橙 #F39800 / 红 #E60012 为基色(派生色均为两色透明度或混色). */
  --lp-bg: #0c0806;
  --lp-orange: #f39800;
  --lp-red: #e60012;
  --lp-text: #fff5e9;
  --lp-dim: #d9c2ad;
  --lp-faint: #8f7765;
  --lp-glass: rgba(255, 245, 233, 0.045);
  --lp-brd: rgba(255, 226, 195, 0.14);

  position: fixed;
  inset: 0;
  overflow: hidden;
  background: var(--lp-bg);
  color: var(--lp-text);
  font-family: var(--font-sans);
  font-size: 14px;
  line-height: 1.5;
}

.mono {
  font-family: var(--font-mono, ui-monospace, monospace);
}

/* ——— aurora background ——— */
.aurora {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
}
.blob {
  position: absolute;
  border-radius: 50%;
  opacity: 0.55;
}
.b1 {
  width: 560px;
  height: 560px;
  background: radial-gradient(circle, var(--lp-orange), transparent 65%);
  top: -140px;
  left: -100px;
  animation: float1 18s ease-in-out infinite alternate;
}
.b2 {
  width: 520px;
  height: 520px;
  background: radial-gradient(circle, var(--lp-red), transparent 65%);
  bottom: -160px;
  right: -80px;
  animation: float2 22s ease-in-out infinite alternate;
}
.b3 {
  width: 420px;
  height: 420px;
  background: radial-gradient(circle, var(--lp-orange), transparent 65%);
  top: 30%;
  right: 12%;
  animation: float3 16s ease-in-out infinite alternate;
}
.b4 {
  width: 460px;
  height: 460px;
  background: radial-gradient(circle, var(--lp-red), transparent 65%);
  bottom: 6%;
  left: 8%;
  animation: float4 20s ease-in-out infinite alternate;
}
.b5 {
  width: 380px;
  height: 380px;
  background: radial-gradient(circle, var(--lp-orange), transparent 65%);
  top: 8%;
  left: 42%;
  animation: float1 24s ease-in-out infinite alternate-reverse;
}
@keyframes float1 {
  0% {
    transform: translate(0, 0) scale(1);
  }
  100% {
    transform: translate(140px, 120px) scale(1.25);
  }
}
@keyframes float2 {
  0% {
    transform: translate(0, 0) scale(1.1);
  }
  100% {
    transform: translate(-160px, -90px) scale(0.85);
  }
}
@keyframes float3 {
  0% {
    transform: translate(0, 0) scale(0.9);
  }
  100% {
    transform: translate(-120px, 140px) scale(1.2);
  }
}
@keyframes float4 {
  0% {
    transform: translate(0, 0) scale(1);
  }
  100% {
    transform: translate(120px, -120px) scale(1.15);
  }
}
.aurora::after {
  content: '';
  position: absolute;
  inset: 0;
  background: radial-gradient(
    120% 120% at 50% 40%,
    transparent 30%,
    rgba(12, 8, 6, 0.55) 75%,
    rgba(12, 8, 6, 0.92) 100%
  );
}

.particles {
  position: absolute;
  inset: 0;
  z-index: 1;
  pointer-events: none;
}

/* ——— brand ——— */
.brand {
  position: absolute;
  top: 30px;
  left: 34px;
  z-index: 6;
  display: flex;
  align-items: center;
  gap: 11px;
  animation: rise 0.8s 0.1s cubic-bezier(0.2, 0.75, 0.2, 1) both;
}
.brand-logo {
  width: 38px;
  height: 42px;
  object-fit: contain;
  display: block;
  flex: 0 0 auto;
  filter: drop-shadow(0 4px 10px rgba(243, 152, 0, 0.35));
}
.brand-text {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: space-between;
  height: 40px;
}
.brand-name {
  font-weight: 700;
  font-size: 36px;
  letter-spacing: 0.1945em;
  margin-right: -0.1945em;
  line-height: 0.72;
}
.brand-name__cd {
  background: linear-gradient(90deg, var(--lp-orange), var(--lp-red));
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
}
.brand-sub {
  font-size: 10px;
  font-weight: 500;
  letter-spacing: 0.08em;
  margin-right: -0.08em;
  line-height: 0.9;
  color: var(--lp-dim);
  white-space: nowrap;
}

/* ——— layout ——— */
.wrap {
  position: relative;
  z-index: 5;
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 40px;
}

/* glass card with animated glow border */
.card-shell {
  position: relative;
  width: 100%;
  max-width: 440px;
  animation: cardIn 1.05s cubic-bezier(0.2, 0.75, 0.2, 1) both;
  transition: transform 0.1s ease-out;
}
.card-shell::before {
  content: '';
  position: absolute;
  inset: -1.5px;
  border-radius: 27px;
  z-index: 0;
  background: linear-gradient(135deg, rgba(243, 152, 0, 0.75), rgba(230, 0, 18, 0.45), rgba(243, 152, 0, 0.65));
  opacity: 0.55;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
.card {
  position: relative;
  z-index: 1;
  border-radius: 26px;
  padding: 40px 38px 34px;
  background: linear-gradient(160deg, rgba(42, 25, 15, 0.9), rgba(18, 10, 7, 0.93));
  border: 1px solid var(--lp-brd);
  box-shadow:
    0 30px 80px -20px rgba(0, 0, 0, 0.7),
    inset 0 1px 0 rgba(255, 255, 255, 0.18);
  overflow: hidden;
}
.card::after {
  content: '';
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: 120px;
  pointer-events: none;
  z-index: 3;
  background: radial-gradient(80% 120% at 30% -20%, rgba(255, 235, 210, 0.14), transparent 70%);
}
.card__pool {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 130px;
  z-index: 0;
  pointer-events: none;
  background: radial-gradient(
    70% 100% at 50% 120%,
    rgba(243, 152, 0, 0.22),
    rgba(230, 0, 18, 0.13) 50%,
    transparent 75%
  );
}

.eyebrow {
  position: relative;
  z-index: 4;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-family: var(--font-mono, monospace);
  font-size: 11px;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--lp-dim);
  padding: 5px 11px;
  border-radius: 999px;
  border: 1px solid var(--lp-brd);
  background: rgba(255, 255, 255, 0.04);
  margin-bottom: 20px;
}
.eyebrow__dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--lp-orange);
  box-shadow: 0 0 10px 1px rgba(243, 152, 0, 0.75);
}
.headline {
  position: relative;
  z-index: 4;
  font-weight: 700;
  font-size: 30px;
  letter-spacing: -0.025em;
  line-height: 1.14;
}
.headline__grad {
  background: linear-gradient(
    100deg,
    var(--lp-orange),
    var(--lp-red),
    var(--lp-orange)
  );
  background-size: 240% 100%;
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
}
.lede {
  position: relative;
  z-index: 4;
  color: var(--lp-dim);
  font-size: 14.5px;
  margin-top: 10px;
}

.login-form {
  position: relative;
  z-index: 4;
  margin-top: 26px;
}

/* ——— banner ——— */
.banner {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 11px 14px;
  border-radius: 13px;
  background: rgba(244, 63, 94, 0.13);
  border: 1px solid rgba(244, 63, 94, 0.4);
  color: #fda4af;
  font-size: 13px;
  line-height: 1.5;
  margin-bottom: 18px;
}
.banner--locked {
  background: rgba(245, 158, 11, 0.13);
  border-color: rgba(245, 158, 11, 0.4);
  color: #fcd34d;
}
.banner__icon {
  flex-shrink: 0;
  margin-top: 1px;
}

/* ——— fields ——— */
.field {
  margin-bottom: 15px;
}
.field__label {
  display: block;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--lp-dim);
  margin-bottom: 8px;
}
.inwrap {
  position: relative;
  display: flex;
  align-items: center;
}
.inwrap__ic {
  position: absolute;
  left: 15px;
  color: var(--lp-faint);
  display: flex;
  pointer-events: none;
  transition: color 0.2s;
}
.inwrap__ic svg {
  width: 18px;
  height: 18px;
}
.field__input {
  width: 100%;
  padding: 14px 15px 14px 45px;
  border-radius: 14px;
  background: rgba(19, 10, 6, 0.55);
  border: 1px solid var(--lp-brd);
  color: var(--lp-text);
  font-family: var(--font-sans);
  font-size: 14.5px;
  outline: none;
  transition:
    border-color 0.2s,
    box-shadow 0.2s,
    background 0.2s;
}
.field__input::placeholder {
  color: var(--lp-faint);
}
.field__input:focus {
  border-color: transparent;
  box-shadow:
    0 0 0 1.5px var(--lp-orange),
    0 0 26px rgba(243, 152, 0, 0.35);
  background: rgba(19, 10, 6, 0.75);
}
.inwrap:focus-within .inwrap__ic {
  color: var(--lp-orange);
}
.inwrap--error .field__input {
  border-color: rgba(244, 63, 94, 0.6);
}
.field__input:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.reveal {
  position: absolute;
  right: 13px;
  background: none;
  border: none;
  color: var(--lp-faint);
  cursor: pointer;
  display: flex;
  padding: 5px;
  transition: color 0.2s;
}
.reveal:hover {
  color: var(--lp-orange);
}
.reveal svg {
  width: 18px;
  height: 18px;
}
.field__error {
  display: block;
  font-size: 12px;
  color: #fda4af;
  margin-top: 7px;
}

/* ——— submit ——— */
.submit {
  position: relative;
  width: 100%;
  margin-top: 7px;
  padding: 16px;
  border-radius: 15px;
  border: none;
  cursor: pointer;
  overflow: hidden;
  font-family: var(--font-sans);
  font-size: 15px;
  font-weight: 700;
  color: #fff;
  letter-spacing: 0.01em;
  background: linear-gradient(100deg, var(--lp-orange), var(--lp-red), var(--lp-orange));
  background-size: 200% 100%;
  box-shadow:
    0 12px 34px -8px rgba(243, 152, 0, 0.55),
    inset 0 1px 0 rgba(255, 255, 255, 0.3);
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  transition: transform 0.15s;
}
.submit:hover:not(:disabled) {
  transform: translateY(-2px);
  box-shadow:
    0 18px 44px -8px rgba(243, 152, 0, 0.72),
    inset 0 1px 0 rgba(255, 255, 255, 0.3);
}
.submit:active:not(:disabled) {
  transform: translateY(0);
}
.submit:disabled {
  opacity: 0.65;
  cursor: not-allowed;
  animation: none;
}
.submit__arrow {
  width: 17px;
  height: 17px;
}
.submit__shine {
  position: absolute;
  top: 0;
  left: -60%;
  width: 45%;
  height: 100%;
  background: linear-gradient(90deg, transparent, rgba(255, 255, 255, 0.55), transparent);
  transform: skewX(-20deg);
}
.submit:hover:not(:disabled) .submit__shine {
  animation: shine 0.85s ease;
}
@keyframes shine {
  0% {
    left: -60%;
  }
  100% {
    left: 130%;
  }
}
.spinner {
  display: inline-block;
  width: 15px;
  height: 15px;
  border: 2px solid rgba(255, 255, 255, 0.35);
  border-top-color: #fff;
  border-radius: 50%;
  animation: spin 0.7s linear infinite;
  flex-shrink: 0;
}

/* ——— trust bar ——— */
.trust {
  position: absolute;
  bottom: 26px;
  left: 0;
  right: 0;
  z-index: 6;
  display: flex;
  justify-content: center;
  gap: 16px;
  font-family: var(--font-mono, monospace);
  font-size: 11px;
  letter-spacing: 0.06em;
  color: var(--lp-faint);
  animation: rise 0.9s 0.9s ease both;
}
.trust__s {
  opacity: 0.5;
}

/* ——— entrance ——— */
@keyframes cardIn {
  from {
    opacity: 0;
    transform: translateY(30px) scale(0.975);
  }
  to {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}
@keyframes rise {
  from {
    opacity: 0;
    transform: translateY(15px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .blob,
  .card-shell,
  .brand,
  .trust {
    animation: none;
  }
  .card-shell {
    transition: none;
  }
  .particles {
    display: none;
  }
}

@media (max-width: 520px) {
  .trust {
    display: none;
  }
  .card {
    padding: 32px 26px 28px;
  }
  .headline {
    font-size: 26px;
  }
}
</style>

<style scoped>
.login-page--overflow { overflow-y: auto; overscroll-behavior: contain; }
.login-page--overflow .wrap { min-height: var(--login-scroll-height); align-items: flex-start; padding-top: var(--login-card-top); }
.login-page--overflow .trust { position: relative; bottom: auto; padding: 12px 16px 20px; }
</style>
