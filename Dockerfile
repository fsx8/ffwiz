# ffwiz container image — used by goreleaser dockers_v2.
# goreleaser copies the prebuilt static binaries into the build context under
# $TARGETPLATFORM/, so this Dockerfile only provides the runtime: ffmpeg plus
# the VAAPI / Quick Sync drivers, which work with `--device /dev/dri`.
#
# Built twice: the default image carries the Intel drivers (x86_64 only), the
# -amd image adds Mesa through EXTRA_PACKAGES. NVIDIA needs glibc, so it has
# its own Dockerfile.nvidia.
FROM alpine:3.25

ARG EXTRA_PACKAGES=""
RUN apk add --no-cache ffmpeg ca-certificates tzdata $EXTRA_PACKAGES \
    && if [ "$(apk --print-arch)" = x86_64 ]; then \
        apk add --no-cache intel-media-driver libva-intel-driver onevpl-intel-gpu; \
    fi \
    && addgroup -S ffwiz \
    && adduser -S -G ffwiz -h /media ffwiz

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/ffwiz /usr/local/bin/ffwiz
RUN chmod +x /usr/local/bin/ffwiz

WORKDIR /media
USER ffwiz
ENTRYPOINT ["ffwiz"]
