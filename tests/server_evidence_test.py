import importlib.util
from pathlib import Path
import unittest

spec=importlib.util.spec_from_file_location('cloud',Path(__file__).parents[1]/'tools/cloud.py')
c=importlib.util.module_from_spec(spec);spec.loader.exec_module(c)

class ServerEvidenceTest(unittest.TestCase):
    def metrics(self, published=10, sessions=2, backlog=0):
        return '\n'.join([f'tx_msgq_sessions {sessions}',f'tx_msgq_backlog_messages {backlog}',f'tx_msgq_backlog_bytes {backlog}',
            f'tx_msgq_downlink_published_total{{kind="session"}} {published}',
            'tx_msgq_downlink_publish_errors_total{kind="session"} 0','tx_msgq_replay_reclaimed_sessions_total 0'])
    def test_closed_accounting_and_missing_is_not_zero(self):
        a=c.mailbox_metrics(self.metrics());b=c.mailbox_metrics(self.metrics(15))
        c.check_server_evidence(a,b,2,5)
        for text in ['',self.metrics().replace('tx_msgq_backlog_bytes 0',''),self.metrics().replace('sessions 2','sessions NaN')]:
            with self.assertRaises(ValueError):c.mailbox_metrics(text)
        for text in [self.metrics(15,0),self.metrics(15,2,1),self.metrics(14),self.metrics(9),self.metrics(15).replace('kind="session"} 0','kind="session"} 1')]:
            with self.assertRaises(ValueError):c.check_server_evidence(a,c.mailbox_metrics(text),2,5)
    def test_incomplete_response_cannot_prove_zero_loss(self):
        row={'AckSubmitted':True,'Sent':2,'Completed':2,'ExpectedDown':5,'ReceivedDown':5,'Invalid':0,'Pending':0}
        self.assertEqual(c.closed_counts([row]),5)
        for key in ['Completed','ReceivedDown']:
            bad=dict(row);bad[key]-=1
            with self.assertRaises(ValueError):c.closed_counts([bad])
        with self.assertRaises(ValueError):c.closed_counts([])
        bad=dict(row,AckSubmitted=False)
        with self.assertRaises(ValueError):c.closed_counts([bad])

if __name__=='__main__': unittest.main()
