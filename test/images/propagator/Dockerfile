# The tag propagation e2e app. The binary is built on the host (see
# test/run-k3d-tests.sh) and copied into an image with no shell.
FROM gcr.io/distroless/static-debian12:nonroot
COPY propagator /propagator
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/propagator"]
