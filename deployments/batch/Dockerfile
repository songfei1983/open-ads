# Runs the periodic sandbox jobs; source is baked so the snapshot writer shares
# the same direct-service mode as the batch task.
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS runtime
# Alpine 3.25 publishes one BusyBox revision for both runtime architectures.
RUN case "$(apk --print-arch)" in \
      x86_64|aarch64) bb=1.38.0-r13 ;; \
      *) echo "Unreviewed Alpine architecture" >&2; exit 1 ;; \
    esac && apk add --no-cache --upgrade \
    "busybox=$bb" "busybox-binsh=$bb" \
    python3=3.14.11-r0 mariadb-client=11.8.10-r0 valkey-cli=9.2.2-r0
ARG VCS_REF
LABEL org.opencontainers.image.revision=$VCS_REF
WORKDIR /app
COPY deployments/demo/analytics.py deployments/demo/performance.sql /app/deployments/demo/
COPY deployments/batch/run-job.sh deployments/batch/entrypoint.sh /usr/local/bin/
COPY deployments/batch/crontab /etc/crontabs/root
RUN chmod 0755 /usr/local/bin/run-job.sh /usr/local/bin/entrypoint.sh \
    && chmod 0600 /etc/crontabs/root
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
