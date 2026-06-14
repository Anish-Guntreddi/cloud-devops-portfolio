# LinkForge static web UI served by nginx, with /api and /r proxied to the api.
FROM nginx:1.27-alpine

# Drop the default site and install ours.
RUN rm -f /etc/nginx/conf.d/default.conf
COPY nginx.conf /etc/nginx/conf.d/linkforge.conf
COPY html/ /usr/share/nginx/html/

EXPOSE 80

# NOTE: we deliberately do NOT run `nginx -t` at build time. The config declares
# an upstream to the `linkforge-api` Kubernetes Service, which only resolves
# inside the cluster at runtime (via the pod's resolv.conf search domains), not
# in the build sandbox. nginx validates + resolves it at pod startup instead.

HEALTHCHECK --interval=10s --timeout=3s --retries=3 \
    CMD wget -qO- http://127.0.0.1/healthz || exit 1
