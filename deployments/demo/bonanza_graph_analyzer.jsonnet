local statePath = std.extVar('STATE_PATH');

{
  global: { diagnosticsHttpServer: {
    httpServers: [{
      listenAddresses: [':9986'],
      authenticationPolicy: { allow: {} },
    }],
    enablePrometheus: true,
    enablePprof: true,
  } },

  storageGrpcClient: {
    address: 'unix://%s/bonanza_storage_frontend.sock' % statePath,
  },

  parsedObjectPool: {
    cacheReplacementPolicy: 'LEAST_RECENTLY_USED',
    count: 1e4,
    sizeBytes: 1e8,
  },
  bufferedObjectsLimit: {
    count: 1e4,
    sizeBytes: 1e8,
  },
  bufferedObjectsCacheReplacementPolicy: 'LEAST_RECENTLY_USED',

  // Connection to scheduler to pick up analysis requests from clients.
  remoteWorkerGrpcClient: {
    address: 'unix://%s/bonanza_scheduler_workers.sock' % statePath,
  },
  platformPrivateKeys: [
    |||
      -----BEGIN PRIVATE KEY-----
      MC4CAQAwBQYDK2VuBCIEIGj7JFSHq/ymhdgmGwQ1H/qeMPJu8ue2Iqudbbcb+lJQ
      -----END PRIVATE KEY-----
    |||,
  ],
  clientCertificateVerifier: {
    clientCertificateAuthorities: |||
      -----BEGIN CERTIFICATE-----
      MIIBFjCByaADAgECAhQlTQG2VhL0NaJ6YQNG1PTV9ToC9TAFBgMrZXAwADAgFw0y
      NTA3MjExMzU5NDVaGA8yMDUyMTIwNjEzNTk0NVowADAqMAUGAytlcAMhAAKWO7Ag
      zpOFze4lA2eNnk/pfBQPJWo89n8A3p6tbhx/o1MwUTAdBgNVHQ4EFgQUrxStcD6E
      18Zcj7250S3HUujNZW0wHwYDVR0jBBgwFoAUrxStcD6E18Zcj7250S3HUujNZW0w
      DwYDVR0TAQH/BAUwAwEB/zAFBgMrZXADQQDgJdQPpgGm+UDER+Kc/HzXJOyzWqAA
      sQ1zyHaR2bN9rxbDuTRSgsIZxvw/3UAyjEkwWz8uCI28kf2K+GWOcb0K
      -----END CERTIFICATE-----
    |||,
    validationJmespathExpression: { expression: '`true`' },
    metadataExtractionJmespathExpression: { expression: '`{}`' },
  },
  workerId: { host: std.extVar('HOSTNAME') },
  evaluationConcurrency: 1,
  uploadConcurrency: std.extVar('NCPU'),
  cacheLookupResultIndirectionMaximumAge: '86400s',
  cacheTagSignaturePrivateKey: |||
    -----BEGIN PRIVATE KEY-----
    MC4CAQAwBQYDK2VwBCIEILuItqT41U8tiihOVYpTbnMLkjrLVyjPCp8Qhx2vzdQj
    -----END PRIVATE KEY-----
  |||,
}
