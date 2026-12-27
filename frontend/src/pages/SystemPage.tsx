import { useState } from 'react';
import Box from '@mui/material/Box';
import Tab from '@mui/material/Tab';
import Tabs from '@mui/material/Tabs';
import CloudUploadOutlinedIcon from '@mui/icons-material/CloudUploadOutlined';
import HistoryOutlinedIcon from '@mui/icons-material/HistoryOutlined';
import KeyOutlinedIcon from '@mui/icons-material/KeyOutlined';
import PeopleOutlineIcon from '@mui/icons-material/PeopleOutline';
import StorageOutlinedIcon from '@mui/icons-material/StorageOutlined';
import { PageHeader } from '../components/PageHeader';
import { useI18n } from '../i18n/context';
import { ApiKeysTab } from './system/ApiKeysTab';
import { AuditLogsTab } from './system/AuditLogsTab';
import { BackupTab } from './system/BackupTab';
import { StorageTab } from './system/StorageTab';
import { UsersTab } from './system/UsersTab';

type SystemTab = 'storage' | 'backup' | 'users' | 'keys' | 'logs';

export function SystemPage() {
  const { t } = useI18n();
  const [tab, setTab] = useState<SystemTab>('storage');

  return (
    <Box>
      <PageHeader title={t('system.title')} subtitle={t('system.subtitle')} />

      <Tabs
        value={tab}
        onChange={(_, next: SystemTab) => setTab(next)}
        variant="scrollable"
        scrollButtons="auto"
        allowScrollButtonsMobile
        sx={{
          mb: 2.5,
          borderBottom: 1,
          borderColor: 'divider',
          '& .MuiTab-root': { px: { xs: 1.25, sm: 2 } },
        }}
      >
        <Tab
          value="storage"
          icon={<StorageOutlinedIcon fontSize="small" />}
          iconPosition="start"
          label={t('system.tab.storage')}
        />
        <Tab
          value="backup"
          icon={<CloudUploadOutlinedIcon fontSize="small" />}
          iconPosition="start"
          label={t('system.tab.backup')}
        />
        <Tab
          value="users"
          icon={<PeopleOutlineIcon fontSize="small" />}
          iconPosition="start"
          label={t('system.tab.users')}
        />
        <Tab
          value="keys"
          icon={<KeyOutlinedIcon fontSize="small" />}
          iconPosition="start"
          label={t('system.tab.keys')}
        />
        <Tab
          value="logs"
          icon={<HistoryOutlinedIcon fontSize="small" />}
          iconPosition="start"
          label={t('system.tab.logs')}
        />
      </Tabs>

      {tab === 'storage' && <StorageTab />}
      {tab === 'backup' && <BackupTab />}
      {tab === 'users' && <UsersTab />}
      {tab === 'keys' && <ApiKeysTab />}
      {tab === 'logs' && <AuditLogsTab />}
    </Box>
  );
}
