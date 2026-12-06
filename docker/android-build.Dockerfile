# Android build environment for the StavStore app (Droid-ify fork). Nothing is installed on the host.
FROM eclipse-temurin:21-jdk-noble

ARG CMDLINE_TOOLS=commandlinetools-linux-17093898_latest.zip
ARG PLATFORM="platforms;android-37.1"
ARG BUILD_TOOLS="build-tools;37.0.0"
# AGP 9.4's default build-tools; baked in so Gradle doesn't fetch it in every throwaway container.
ARG AGP_BUILD_TOOLS="build-tools;36.0.0"

ENV ANDROID_HOME=/opt/android-sdk \
    ANDROID_SDK_ROOT=/opt/android-sdk
ENV PATH=$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$ANDROID_HOME/build-tools/37.0.0:$PATH

RUN apt-get update \
 && apt-get install -y --no-install-recommends unzip git ca-certificates curl \
 && rm -rf /var/lib/apt/lists/*

RUN mkdir -p $ANDROID_HOME/cmdline-tools \
 && curl -fsSL -o /tmp/ct.zip https://dl.google.com/android/repository/$CMDLINE_TOOLS \
 && unzip -q /tmp/ct.zip -d /tmp/ct && mv /tmp/ct/cmdline-tools $ANDROID_HOME/cmdline-tools/latest \
 && rm -rf /tmp/ct /tmp/ct.zip \
 && yes | sdkmanager --licenses >/dev/null \
 && sdkmanager "platform-tools" "$PLATFORM" "$BUILD_TOOLS" "$AGP_BUILD_TOOLS" >/dev/null \
 # Writable so AGP can fetch any extra component it decides it needs, as the non-root build user.
 && chmod -R a+rwX $ANDROID_HOME \
 && mkdir -p /home/builder /cache/gradle && chmod 1777 /home/builder /cache /cache/gradle

WORKDIR /src/app
