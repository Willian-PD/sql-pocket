import { describe, expect, it } from 'vitest';
import { importOracleConnections } from './sqlDevImporter';

describe('Oracle SQL Developer & tnsnames.ora Importer', () => {
  it('parses SQL Developer connections.json and infers PROD/HML/DEV environments', () => {
    const json = JSON.stringify({
      connections: [
        {
          name: 'ERP_PROD_PRINCIPAL',
          info: {
            hostname: '10.20.30.40',
            port: '1521',
            serviceName: 'ERPPRD',
            user: 'svc_plantao',
          },
        },
        {
          name: 'FINANCEIRO_HML',
          info: {
            hostname: 'hml-db.internal',
            port: 1522,
            sid: 'FINHML',
            user: 'app_hml',
          },
        },
      ],
    });

    const res = importOracleConnections(json, 'connections.json');
    expect(res.connections).toHaveLength(2);
    expect(res.connections[0]).toMatchObject({
      name: 'ERP_PROD_PRINCIPAL',
      environment: 'PROD',
      host: '10.20.30.40',
      port: 1521,
      serviceName: 'ERPPRD',
      username: 'svc_plantao',
    });
    expect(res.connections[1]).toMatchObject({
      name: 'FINANCEIRO_HML',
      environment: 'HML',
      port: 1522,
      sid: 'FINHML',
    });
  });

  it('parses tnsnames.ora including TCPS/SSL and comments', () => {
    const tns = `
# Comentario corporativo
ORACLE_PROD =
  (DESCRIPTION =
    (ADDRESS = (PROTOCOL = TCPS)(HOST = ora-prod.corp.local)(PORT = 2484))
    (CONNECT_DATA =
      (SERVER = DEDICATED)
      (SERVICE_NAME = PRODDB.CORP)
    )
  )

LOCAL_DEV =
  (DESCRIPTION =
    (ADDRESS = (PROTOCOL = TCP)(HOST = 127.0.0.1)(PORT = 1521))
    (CONNECT_DATA = (SID = XE))
  )
`;
    const res = importOracleConnections(tns, 'tnsnames.ora');
    expect(res.connections).toHaveLength(2);
    expect(res.connections[0]).toMatchObject({
      name: 'ORACLE_PROD',
      environment: 'PROD',
      host: 'ora-prod.corp.local',
      port: 2484,
      serviceName: 'PRODDB.CORP',
      ssl: true,
    });
    expect(res.connections[1]).toMatchObject({
      name: 'LOCAL_DEV',
      environment: 'DEV',
      host: '127.0.0.1',
      port: 1521,
      sid: 'XE',
      ssl: false,
    });
  });
});
