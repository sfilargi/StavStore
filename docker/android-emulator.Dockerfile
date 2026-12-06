# Headless Android emulator (KVM) for end-to-end tests of the StavStore app against the catalog.
FROM stavstore-android-build:latest
ARG SYSTEM_IMAGE="system-images;android-36;aosp_atd;x86_64"
RUN apt-get update && apt-get install -y --no-install-recommends \
      libpulse0 libgl1 libnss3 libxcomposite1 libxcursor1 libxi6 libxtst6 libasound2t64 libxdamage1 libxkbfile1 \
 && rm -rf /var/lib/apt/lists/* \
 && sdkmanager "emulator" "$SYSTEM_IMAGE" >/dev/null \
 && echo no | avdmanager create avd -n e2e -k "$SYSTEM_IMAGE" -d pixel_6 \
 && chmod -R a+rwX /opt/android-sdk /root 2>/dev/null || true
ENV PATH=/opt/android-sdk/emulator:$PATH ANDROID_AVD_HOME=/root/.android/avd
