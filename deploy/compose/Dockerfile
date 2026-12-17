FROM scratch
COPY bin/web-api bin/web-migrate bin/web-govern /
COPY migrations /migrations
USER 65532:65532
CMD ["/web-api"]
