package pipe

import (
	"github.com/sagernet/sing/common/buf"
	N "github.com/sagernet/sing/common/network"
)

var _ N.ReadWaiter = (*pipe)(nil)

func (p *pipe) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	p.readWaitOptions = options
	return false
}

func (p *pipe) WaitReadBuffer() (*buf.Buffer, error) {
	data, err := p.receive()
	if err != nil {
		return nil, err
	}
	buffer := p.readWaitOptions.NewBuffer()
	n, err := buffer.Write(data)
	p.rdTx <- n
	if err != nil {
		buffer.Release()
		return nil, err
	}
	p.readWaitOptions.PostReturn(buffer)
	return buffer, nil
}
