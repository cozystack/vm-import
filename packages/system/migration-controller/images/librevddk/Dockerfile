# LibreVDDK (Apache-2.0) in the layout CDI expects of a VDDK image: the init
# container copies the kit to /opt, where nbdkit loads it as VMware's library.
FROM alpine:3.22 AS kit
ARG VERSION=26.12.09
ARG BUILD=57cac4fe4330
ARG SHA256=76a0c42fa3cb436a00bea252cbbea5daa3eb7a41f407d6063e48d2e309b2ca86
RUN set -eu; \
	wget -q -O /kit.tar.gz "https://github.com/AltaStor/LibreVDDK/releases/download/v${VERSION}/librevddk-runtime-${VERSION}-${BUILD}.tar.gz"; \
	echo "${SHA256}  /kit.tar.gz" | sha256sum -c -; \
	mkdir /vmware-vix-disklib-distrib; \
	tar -xzf /kit.tar.gz -C /vmware-vix-disklib-distrib --strip-components=1; \
	test -e /vmware-vix-disklib-distrib/lib64/libvixDiskLib.so.8

FROM alpine:3.22
COPY --from=kit /vmware-vix-disklib-distrib /vmware-vix-disklib-distrib
USER 1001
ENTRYPOINT ["cp", "-dR", "/vmware-vix-disklib-distrib", "/opt"]
