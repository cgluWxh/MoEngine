// Delegate to each frame's own src origin, not to arbitrary navigations.
// Both Core → Lite and Lite → app must allow the feature. Browser prompts still apply.
const features = [
  'serial',
  'usb',
  'bluetooth',
  'hid',
  'midi',
  'gamepad',
  'camera',
  'microphone',
  'display-capture',
  'captured-surface-control',
  'speaker-selection',
  'clipboard-read',
  'clipboard-write',
  'geolocation',
  'local-fonts',
  'keyboard-map',
  'accelerometer',
  'gyroscope',
  'magnetometer',
  'xr-spatial-tracking',
  'fullscreen',
  'autoplay',
  'picture-in-picture',
  'encrypted-media',
  'screen-wake-lock',
  'web-share',
  'window-management',
  'on-device-speech-recognition',
  'local-network-access',
  'local-network',
  'loopback-network',
]

// Chromium warns on unrecognized directives; other browsers may not expose this API.
const policy = (globalThis.document as Document & { featurePolicy?: { features?(): string[] } })
  ?.featurePolicy
const supported = policy?.features?.()
export const browserPermissions = features
  .filter((name) => !supported || supported.includes(name))
  .join('; ')
