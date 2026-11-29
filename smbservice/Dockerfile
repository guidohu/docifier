# Samba sidecar for docifier's SMB scanner folders: scanners log in with the
# login of one SMB folder and drop their scans on its share; docifier takes
# them off at once. See entrypoint.sh and smb.conf.
FROM debian:bookworm-slim

# Files on the shares belong to docifier's user, which has the same UID/GID
# here as in the docifier image.
ARG UID=10001
ARG GID=10001
RUN apt-get update && apt-get install -y --no-install-recommends \
        samba \
        tini \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system --gid ${GID} docifier \
    && useradd --system --uid ${UID} --gid ${GID} --no-create-home \
        --shell /usr/sbin/nologin docifier \
    && rm -f /etc/samba/smb.conf

COPY smb.conf /etc/samba/smb.conf
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 755 /usr/local/bin/entrypoint.sh

EXPOSE 445

HEALTHCHECK --interval=10s --timeout=5s --retries=5 --start-period=10s \
    CMD bash -c 'exec 3<>/dev/tcp/127.0.0.1/445' || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
